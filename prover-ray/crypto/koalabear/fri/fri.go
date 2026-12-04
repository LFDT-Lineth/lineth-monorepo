package fri

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"math/bits"
	"slices"
	"sync"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/parallel"
	"github.com/consensys/gnark-crypto/field/koalabear"
	"github.com/consensys/gnark-crypto/field/koalabear/extensions"
	"github.com/consensys/gnark-crypto/field/koalabear/fft"
)

// Params holds the FRI configuration and precomputed per-level data.
// Build once with NewParams; reuse across many Prove/Verify calls.
type Params struct {
	LogCodewordSize  uint8 // log2 of the codeword domain size
	LogPlainTextSize uint8 // log2 of the plaintext polynomial size; always numRounds + logFinalPolySize
	NumQueries       uint  // number of independent queries (controls soundness error ≈ (1-δ)^Q)
	// MerkleCapHeight is the height of the Merkle cap sent once per committed
	// tree (input trees and running FRI layers): the proof carries the tree's
	// 2^MerkleCapHeight frontier nodes and every query branch stops at that
	// frontier. Each tree clamps it to its own height-1. Zero (the default)
	// disables capping: branches climb to the root and caps are empty. See
	// [OptimalMerkleCapHeight].
	MerkleCapHeight uint8
	// MerkleHash is the hash of every Merkle tree the PCS builds and opens
	// (see [MerkleHash]); the zero value is KoalaBear Poseidon2. Prover and
	// verifier must agree on it.
	MerkleHash MerkleHash

	logFinalPolySize uint8         // logFinalPolySize = log2(the final polynomial's degree + 1)
	domains          []*fft.Domain // domains[j] has cardinality 2^(LogCodewordSize-j), generator ωⱼ
	domainsLight     []domainLight // domainLight stores only the cardinality and the domain generator
}

func (p Params) numRounds() uint8 { return p.LogPlainTextSize - p.logFinalPolySize }

// MinFoldedSizeLog2 is log2 of the smallest plaintext size whose level is
// folded: a level of size 2^logFinalPolySize joins at the boundary round
// numRounds, after the last fold, where it is checked to be constant instead
// (see checkFolds) and weighted by the last fold challenge rather than a
// squared one (see levelAlphaDeep).
func (p Params) MinFoldedSizeLog2() uint8 { return p.logFinalPolySize + 1 }

type Option func(c *Params) error

// LogFinalPolySize sets the log2 of the number of coefficients FRI folds down
// to before stopping (default 0: fold to a single constant). Folding stops
// earlier the larger this is, trading fold rounds for a larger revealed
// final polynomial.
func LogFinalPolySize(log2Size uint8) Option {
	return func(c *Params) error {
		c.logFinalPolySize = log2Size
		return nil
	}
}

// WithMerkleHash sets the hash of the Merkle trees (see [MerkleHash]).
func WithMerkleHash(hash MerkleHash) Option {
	return func(c *Params) error {
		if err := hash.Validate(); err != nil {
			return err
		}
		c.MerkleHash = hash
		return nil
	}
}

const MaxLogCodewordSize = 40

// NewParams constructs and validates a Params, precomputing r+1 domains and inv(2).
func NewParams(
	logCodewordSize, logPlainTextSize uint8, numQueries uint,
	opts ...Option,
) (Params, error) {
	res := Params{
		LogCodewordSize:  logCodewordSize,
		LogPlainTextSize: logPlainTextSize,
		NumQueries:       numQueries,
	}

	for _, opt := range opts {
		if err := opt(&res); err != nil {
			return Params{}, err
		}
	}

	if logCodewordSize > MaxLogCodewordSize {
		return Params{}, fmt.Errorf("fri: codeword size too large: 2^%d > 2^%d", logCodewordSize, MaxLogCodewordSize)
	}
	if logPlainTextSize >= logCodewordSize {
		return Params{}, fmt.Errorf("fri: want codeword size > plaintext size, got 2^%d ≤ 2^%d",
			logCodewordSize, logPlainTextSize)
	}
	if numQueries <= 0 {
		return Params{}, fmt.Errorf("fri: numQueries must be positive, got %d", numQueries)
	}
	if res.logFinalPolySize > logPlainTextSize {
		return Params{}, fmt.Errorf("fri: final poly size 2^%d exceeds plaintext size 2^%d",
			res.logFinalPolySize, logPlainTextSize)
	}

	res.domains = make([]*fft.Domain, res.numRounds()+1)
	for j := range res.numRounds() + 1 {
		res.domains[j] = fft.NewDomain(uint64(1) << (logCodewordSize - j))
	}
	res.domainsLight = make([]domainLight, res.numRounds()+1)
	for j := range res.numRounds() + 1 {
		g, err := koalabear.Generator(uint64(1) << (logCodewordSize - j))
		if err != nil {
			return Params{}, err
		}
		res.domainsLight[j] = domainLight{cardinality: uint64(1) << (logCodewordSize - j), generator: g}

	}

	return res, nil
}

// restrictTo returns a Params that runs FRI over the top sub-domain of plaintext
// size 2^topSizeLog2 (which must be <= PlainTextSize), reusing this Params'
// precomputed domains via a slice offset. It lets a single statically-sized
// Params — built once at the maximum supported size — drive proofs whose
// witness is smaller: the number of fold rounds becomes
// topSizeLog2-logFinalPolySize (witness-dependent) rather than p.numRounds,
// and the final polynomial still has size 2^logFinalPolySize. No domains
// are rebuilt and no zero rounds are folded. offset always lands on
// p.numRounds (in the unrestricted array) regardless of topSizeLog2, so
// res.domains[res.numRounds] is always p.domains[p.numRounds] -- the one
// domain NewParams always builds.
func (p Params) restrictTo(topSizeLog2 uint8) (Params, error) {
	if topSizeLog2 < p.logFinalPolySize || topSizeLog2 > p.LogPlainTextSize {
		return Params{}, fmt.Errorf("fri: restrictTo: top size 2^%d outside [2^%d, PlainTextSize=2^%d]",
			topSizeLog2, p.logFinalPolySize, p.LogPlainTextSize)
	}
	offset := p.LogPlainTextSize - topSizeLog2
	res := Params{
		LogCodewordSize:  p.LogCodewordSize - offset,
		LogPlainTextSize: topSizeLog2,
		NumQueries:       p.NumQueries,
		MerkleCapHeight:  p.MerkleCapHeight,
		MerkleHash:       p.MerkleHash,
		logFinalPolySize: p.logFinalPolySize,
		domains:          p.domains[offset:],
	}
	res.domainsLight = p.domainsLight[offset:]
	return res, nil
}

type domainLight struct {
	cardinality uint64
	generator   field.Element
}

// bitReverseExponent maps a bit-reversed-order position to its natural-order
// exponent over a size-2^logSize domain. Codewords are stored in bit-reversed
// order (see RSEncoder.Encode), so the domain point at slot `position` is
// generator^bitReverseExponent(position, logSize).
func bitReverseExponent(position, logSize int) int {
	return int(bits.Reverse64(uint64(position)) >> (64 - uint(logSize)))
}

func domainPoint(domain domainLight, position int) field.Element {
	logSize := bits.TrailingZeros64(domain.cardinality)
	exponent := bitReverseExponent(position, logSize)

	var x field.Element
	x.Exp(domain.generator, big.NewInt(int64(exponent)))
	return x
}

func domainPointExt(domain domainLight, position int) field.Ext {
	return field.Lift(domainPoint(domain, position))
}

// QueryLayerRoots holds the Merkle roots corresponding to one query layer's
// backing trees.
type QueryLayerRoots []field.Octuplet

// RunningQuery holds the running-layer openings for one query. RunningQuery[j-1]
// opens folding round j, so len(RunningQuery) = numRounds-1. Each running
// layer is backed by exactly one tree.
type RunningQuery []Branch

// Level holds one polynomial introduced at the folding round where the running
// polynomial's codeword length matches Columns[0].codewordLen(). Trees are the
// pre-built paired-leaf Merkle trees backing it.
type Level struct {
	Trees []*Tree

	Columns []quotientColumn

	// Powers[c] is the power of alphaDeep weighting Columns[c], and
	// RunningPower the power weighting the running codeword, above every
	// Powers[c] (see deepPowers). Nil Powers numbers the columns 0, 1, … in
	// order, with RunningPower = len(Columns).
	Powers       []int
	RunningPower int

	// DenomBaseInv is the single length-N (codeword-domain size) inverse
	// vector 1/(ω^e − ζ) in natural order (index e = exponent). Every claim
	// point's inverse column is a scaled rotation of this one vector, so the
	// prover batch-inverts N values per level instead of N×P (P = distinct
	// claim points). N is a power of two, so log2(N) is recovered from
	// len(DenomBaseInv) where needed.
	//
	// The opening leaves it nil and sets denoms instead, which builds it on
	// first use (see [Level.denomBaseInv]): a DEEP backend builds it on its
	// own from the generator and ζ.
	DenomBaseInv []field.Ext
	denoms       *levelDenoms
}

// levelDenoms is a level's DenomBaseInv in waiting: 1/(gen^e − zeta), e < n.
type levelDenoms struct {
	gen  field.Element
	n    int
	zeta field.Ext
	once sync.Once
	inv  []field.Ext
	err  error
}

// denomBaseInv returns the level's DenomBaseInv, building it on first use.
func (l Level) denomBaseInv() []field.Ext {
	if l.DenomBaseInv != nil || l.denoms == nil {
		return l.DenomBaseInv
	}
	d := l.denoms
	d.once.Do(func() { d.inv, d.err = denomBaseInverses(d.gen, d.n, d.zeta) })
	if d.err != nil {
		panic(d.err) // checked when the level was built, see newLevelDenoms
	}
	return d.inv
}

// quotientGroup is EvalsAt's internal grouped view of a level: the columns
// that share one claim-point set (production protocols open every row of a
// level at the same handful of points, so there is typically a single group)
// and, per distinct point, the rotation data plus the group's combined
// claimed value.
type quotientGroup struct {
	columns []int        // indices into Level.Columns, in level order
	points  []groupPoint // the group's claim points, in ascending-rotation order
}

// groupPoint is one distinct claim point z = ζ·ω_n^s of a group, carrying its
// E2 rotation-identity data (see claimRotation) and the group's combined
// claim Y_z = Σ_{c ∈ group} alphaDeep^{p(c)} · y_{c,z}, p(c) being column c's
// power (Level.Powers).
type groupPoint struct {
	rot           int
	scale         field.Element
	combinedClaim field.Ext
}

// groupColumnsByClaimPoints partitions a level's columns into quotientGroups
// keyed by their claim-point set (canonically: sorted rotations). Within one
// level all columns share the same domain and ζ, so equal rotations mean
// equal claim points, and rotations are distinct within a column
// (validateColumnShifts), making the per-point claim lookup unambiguous.
func groupColumnsByClaimPoints(columns []quotientColumn, alphaPow []field.Ext) []quotientGroup {
	groups := make([]quotientGroup, 0, 1)
	index := make(map[string]int, 1)
	var key []byte
	for c := range columns {
		column := &columns[c]
		rots := make([]int, len(column.Rotations))
		for k := range column.Rotations {
			rots[k] = column.Rotations[k].Rot
		}
		slices.Sort(rots)
		key = key[:0]
		for _, rot := range rots {
			key = binary.AppendUvarint(key, uint64(rot))
		}
		gi, ok := index[string(key)]
		if !ok {
			gi = len(groups)
			index[string(key)] = gi
			points := make([]groupPoint, len(rots))
			for k, rot := range rots {
				for j := range column.Rotations {
					if column.Rotations[j].Rot == rot {
						points[k] = groupPoint{rot: rot, scale: column.Rotations[j].Scale}
						break
					}
				}
			}
			groups = append(groups, quotientGroup{points: points})
		}
		g := &groups[gi]
		g.columns = append(g.columns, c)
		for k := range g.points {
			for j := range column.Rotations {
				if column.Rotations[j].Rot == g.points[k].rot {
					var t field.Ext
					t.Mul(&alphaPow[c], &column.Claims[j].Value)
					g.points[k].combinedClaim.Add(&g.points[k].combinedClaim, &t)
					break
				}
			}
		}
	}
	return groups
}

// EvalsAt returns this level's evaluations, combined with the running codeword.
// Column c is weighted by alphaDeep^Powers[c] and running by
// alphaDeep^RunningPower (see deepPowers; by default, alphaDeep^c and
// alphaDeep^len(Columns)). A nil running is the zero codeword (see
// ProverState). The result comes from [field.ExtPool]; a caller done with it
// may release it there.
//
// The batched DEEP quotient is computed combine-then-divide: the columns of
// each quotientGroup are first combined into G_g(X) = Σ_{c∈g} alphaDeep^{p(c)}·f_c(X)
// — one multiply-accumulate per (position, column) — and the division happens
// once per (position, DISTINCT point):
//
//	F(X) = running(X)·alphaDeep^R + Σ_g Σ_{z∈g} (G_g(X) − Y_{g,z}) / (X − z)
//
// with p(c) = Powers[c] and R = RunningPower.
//
// rather than once per (position, column, claim). The regrouping is exact
// field arithmetic, so the outputs — and hence roots, fold values, and
// proofs — are bit-identical to the quotient-per-claim form (see
// evalsAtReference in fri_evalsat_test.go).
//
// Both passes run on gnark-crypto's VectorE6 kernels. The divide pass
// reconstructs denominator inverses from DenomBaseInv via the rotation
// identity 1/(ω^e − ζ·ω_n^s) = ω^{−rs}·(1/(ω^{e−rs} − ζ)): point z
// contributes scale_z · DenomBaseInv[(e − rot_z) mod N], where
// e = bitReverse(pos), rot_z = rs mod N, scale_z = ω^{−rs}. Those entries are
// first gathered into a contiguous chunk buffer, then subtracted, scaled and
// multiply-accumulated as whole vectors.
func (l Level) EvalsAt(alphaDeep field.Ext, running []field.Ext) []field.Ext {
	return l.evalsAt(alphaDeep, running, deepBackend != nil)
}

// evalsAtDevice is [Level.EvalsAt] through the layer backend, with the
// running codeword on the device (nil for zero); ok is false when the
// backend declines or the level has no columns.
func (l Level) evalsAtDevice(alphaDeep field.Ext, running DeviceLayer) (DeviceLayer, bool) {
	if layerBackend == nil || len(l.Columns) == 0 {
		return nil, false
	}
	n := l.Columns[0].codewordLen()
	if running != nil && running.Len() != n {
		panic(fmt.Sprintf("fri: Level.EvalsAt: running codeword has %d values, want %d", running.Len(), n))
	}
	powers, runningPower := l.powers()
	table := powerTable(alphaDeep, runningPower)
	alphaPow := make([]field.Ext, len(l.Columns))
	for c, p := range powers {
		alphaPow[c] = table[p]
	}
	alphaTop := table[runningPower]
	groups := groupColumnsByClaimPoints(l.Columns, alphaPow)
	out, ok := layerBackend.Deep(l.deepInput(groups, alphaPow, alphaTop, nil, n), running)
	if !ok {
		return nil, false
	}
	if deepCheck && l.hostColumns() {
		var host []field.Ext
		if running != nil {
			host = running.Download()
		}
		want := l.evalsAt(alphaDeep, host, false)
		got := out.Download()
		for i := range want {
			if want[i] != got[i] {
				panic(fmt.Sprintf("fri: Level.EvalsAt: the layer backend's evaluation %d of %d differs from the CPU's", i, len(want)))
			}
		}
		field.ExtPool.Put(want)
		field.ExtPool.Put(got)
		if host != nil {
			field.ExtPool.Put(host)
		}
	}
	return out, true
}

func (l Level) evalsAt(alphaDeep field.Ext, running []field.Ext, accel bool) []field.Ext {
	if len(l.Columns) == 0 {
		if running == nil {
			return nil
		}
		evals := field.ExtPool.Get(len(running))
		copy(evals, running)
		return evals
	}
	evals := field.ExtPool.Get(l.Columns[0].codewordLen())
	if running != nil && len(running) != len(evals) {
		panic(fmt.Sprintf("fri: Level.EvalsAt: running codeword has %d values, want %d", len(running), len(evals)))
	}

	powers, runningPower := l.powers()
	table := powerTable(alphaDeep, runningPower)
	alphaPow := make([]field.Ext, len(l.Columns))
	for c, p := range powers {
		alphaPow[c] = table[p]
	}
	alphaTop := table[runningPower]

	groups := groupColumnsByClaimPoints(l.Columns, alphaPow)

	if accel {
		in := l.deepInput(groups, alphaPow, alphaTop, running, len(evals))
		if out, ok := deepBackend(in); ok {
			field.ExtPool.Put(evals)
			if deepCheck && l.hostColumns() {
				want := l.evalsAt(alphaDeep, running, false)
				for i := range want {
					if want[i] != out[i] {
						panic(fmt.Sprintf("fri: Level.EvalsAt: the DEEP backend's evaluation %d of %d differs from the CPU's", i, len(want)))
					}
				}
				field.ExtPool.Put(want)
			}
			return out
		}
	}
	if !l.hostColumns() {
		panic("fri: Level.EvalsAt: a column is only in device memory and no DEEP backend took the level")
	}
	denomBaseInv := l.denomBaseInv()
	mask := len(denomBaseInv) - 1
	logSize := bits.TrailingZeros(uint(len(denomBaseInv)))

	// The outer loop over position chunks is embarrassingly parallel:
	// read-only inputs, disjoint writes to evals[start:end]. gbuf is the
	// chunk-sized G_g scratch, reused across groups.
	parallel.Execute(len(evals), func(start, end int) {
		if running != nil {
			field.VecScaleExtExt(evals[start:end], alphaTop, running[start:end])
		} else {
			clear(evals[start:end])
		}

		var (
			gbuf = extensions.VectorE6(field.ExtPool.Get(end - start))
			dbuf = extensions.VectorE6(field.ExtPool.Get(end - start))
			tbuf = extensions.VectorE6(field.ExtPool.Get(end - start))
			ev   = extensions.VectorE6(evals[start:end])
		)
		for gi := range groups {
			g := &groups[gi]

			clear(gbuf)
			// gbuf += α^c · column evaluations, using gnark-crypto's AVX-512
			// VectorE6 kernels (scalar fallback off AVX-512 hardware); the
			// base-column variant exploits the base structure of each entry
			// (6 base muls per element instead of ~24).
			for _, c := range g.columns {
				column := &l.Columns[c]
				if column.isBase() {
					gbuf.ScalarMulAccBase(koalabear.Vector(column.EvalsBase[start:end]), &alphaPow[c])
				} else {
					gbuf.ScalarMulAcc(extensions.VectorE6(column.EvalsExt[start:end]), &alphaPow[c])
				}
			}

			for k := range g.points {
				p := &g.points[k]
				// Gather this point's inverse denominators: e is the
				// natural-order exponent of the position's domain point
				// (codewords are stored at bit-reversed indices); (e - rot) &
				// mask is the correct mod-N index even when the difference is
				// negative (two's-complement, N a power of 2).
				for pos := start; pos < end; pos++ {
					dbuf[pos-start] = denomBaseInv[(bitReverseExponent(pos, logSize)-p.rot)&mask]
				}
				// evals += (G_g - Y_{g,z}) · scale_z · dbuf, scaling before
				// the fused multiply-accumulate saves a pass over evals.
				tbuf.ScalarSub(gbuf, &p.combinedClaim)
				if !p.scale.IsOne() {
					tbuf.ScalarMulByElement(tbuf, &p.scale)
				}
				ev.MulAcc(tbuf, dbuf)
			}
		}
		field.ExtPool.Put(gbuf)
		field.ExtPool.Put(dbuf)
		field.ExtPool.Put(tbuf)
	})
	return evals
}

// powers returns the level's column powers and running power (see Level).
func (l Level) powers() ([]int, int) {
	if l.Powers != nil {
		return l.Powers, l.RunningPower
	}
	powers := make([]int, len(l.Columns))
	for c := range powers {
		powers[c] = c
	}
	return powers, len(l.Columns)
}

// powerTable returns base^0, …, base^n.
func powerTable(base field.Ext, n int) []field.Ext {
	res := make([]field.Ext, n+1)
	res[0] = field.OneExt()
	for i := 1; i <= n; i++ {
		res[i].Mul(&res[i-1], &base)
	}
	return res
}

// Proof is the complete multi-degree FRI proof. Level polynomial Merkle roots
// are NOT stored here — they are passed externally to Verify (the caller
// commits to those polynomials before invoking FRI).
type Proof struct {
	// Running-polynomial FRI path
	RoundRoots []field.Octuplet // Merkle roots for running poly T_1..T_{r-1}
	RoundCaps  []MerkleCap      // Shared Merkle prefixes for T_1..T_{r-1}
	// FinalPoly holds the folded polynomial's 2^logFinalPolySize coefficients.
	FinalPoly      []field.Ext
	RunningQueries []RunningQuery
}

// FullDomainGenerator returns the generator of the full evaluation domain (layer 0, size N).
func (p Params) FullDomainGenerator() field.Element {
	return p.domains[0].Generator
}

// ────────────────────────────────────────────────────────────────────────────────
// Prove — multi-degree FRI prover
// ────────────────────────────────────────────────────────────────────────────────

// provePlan is the validated, precomputed schedule that NewProverState derives
// from the caller-supplied levels: levelAtRound maps a folding round j to the
// level index l introduced there.
type provePlan struct {
	numLevels    uint8
	levelAtRound map[uint8]uint8
}

// buildProvePlan validates levels and computes the provePlan schedule. It
// enforces no two levels are introduced at the same folding round. Round 0
// may have no level (a FixedDomain PCS whose largest size opened is below its
// domain): the running codeword is then zero until the first level joins.
func buildProvePlan(p Params, levels []Level) (provePlan, error) {
	var plan provePlan
	if len(levels) == 0 || len(levels) > 255 {
		return plan, fmt.Errorf("fri: Prove: need between 1 and 255 levels, got %d", len(levels))
	}

	plan.numLevels = uint8(len(levels))
	plan.levelAtRound = make(map[uint8]uint8, plan.numLevels)
	for l := range plan.numLevels {
		if len(levels[l].Columns) == 0 {
			return plan, fmt.Errorf("fri: Prove: levels[%d] has no columns", l)
		}
		logCodewordLen := uint8(utils.Log2Ceil(levels[l].Columns[0].codewordLen()))
		if logCodewordLen > p.LogCodewordSize {
			return plan,
				fmt.Errorf("fri: Prove: levels[%d] codeword length 2^%d exceeds p.LogCodewordSize=%d",
					l, logCodewordLen, p.LogCodewordSize)
		}

		jl := p.LogCodewordSize - logCodewordLen
		if jl > p.numRounds() {
			return plan, fmt.Errorf(
				"fri: Prove: levels[%d] codeword 2^%d gives intro round %d, which exceeds numRounds %d",
				l, logCodewordLen, jl, p.numRounds())
		}
		if _, dup := plan.levelAtRound[jl]; dup {
			return plan, fmt.Errorf("fri: Prove: two levels share intro round %d", jl)
		}
		plan.levelAtRound[jl] = l
		if err := checkLevelTrees(fmt.Sprintf("levels[%d]", l), levels[l].Trees); err != nil {
			return plan, fmt.Errorf("fri: Prove: %w", err)
		}
	}
	return plan, nil
}

func checkLevelTrees(label string, trees []*Tree) error {
	if len(trees) == 0 {
		return fmt.Errorf("%s.Trees is empty", label)
	}
	for i, tree := range trees {
		if tree == nil {
			return fmt.Errorf("%s.Trees[%d] is nil", label, i)
		}
	}
	return nil
}

// ────────────────────────────────────────────────────────────────────────────────
// Proof checks — shape validation, authentication helpers, and fold arithmetic
// ────────────────────────────────────────────────────────────────────────────────

// checkOpeningProofShape validates prf's structure against p and the
// challenge lengths before any authentication or reconstruction runs, so a
// malformed proof can never cause an out-of-bounds access later.
func checkOpeningProofShape(p Params, prf Proof, foldAlphas []field.Ext, positions []int) error {
	var wantRoundRoots uint8
	if p.numRounds() > 0 {
		wantRoundRoots = p.numRounds() - 1
	}
	wantLayersPerRQuery := wantRoundRoots
	if len(prf.RoundRoots) != int(wantRoundRoots) {
		return fmt.Errorf("fri: pcs.Verify: proof has %d round roots, want %d", len(prf.RoundRoots), wantRoundRoots)
	}
	if len(prf.RoundCaps) != int(wantRoundRoots) {
		return fmt.Errorf("fri: pcs.Verify: proof has %d round caps, want %d", len(prf.RoundCaps), wantRoundRoots)
	}
	for j := uint8(1); j < p.numRounds(); j++ {
		height := int(p.LogCodewordSize - j)
		depth := p.merkleCapDepth(height)
		if err := prf.RoundCaps[j-1].Validate(depth); err != nil {
			return fmt.Errorf("fri: pcs.Verify: round %d cap: %w", j, err)
		}
	}
	if len(prf.RunningQueries) != int(p.NumQueries) {
		return fmt.Errorf(
			"fri: pcs.Verify: proof has %d running queries, want %d", len(prf.RunningQueries), p.NumQueries,
		)
	}
	// FinalPoly holds the folded polynomial's coefficients directly (not its
	// codeword): its length alone bounds the degree.
	if want := 1 << p.logFinalPolySize; len(prf.FinalPoly) != want {
		return fmt.Errorf("fri: pcs.Verify: FinalPoly has %d entries, want %d", len(prf.FinalPoly), want)
	}
	if len(foldAlphas) < int(p.numRounds()) {
		return fmt.Errorf("fri: pcs.Verify: %d folding challenges, need at least %d", len(foldAlphas), p.numRounds())
	}
	for k, q := range prf.RunningQueries {
		if len(q) != int(wantLayersPerRQuery) {
			return fmt.Errorf(
				"fri: pcs.Verify: query %d has %d running layers, want %d", k, len(q), wantLayersPerRQuery)
		}
		if codewordSize, s := 1<<p.LogCodewordSize, positions[k]; s < 0 || s >= codewordSize {
			return fmt.Errorf("fri: pcs.Verify: opened position %d out of range [0,%d)", s, codewordSize)
		}
	}
	return nil
}

// resolvedQuery holds every fold input for one query, already authenticated
// against the committed trees and (for every level) reconstructed by the
// caller. checkFolds consumes only this: it never touches a row, a root, a
// branch, or alpha_DEEP.
type resolvedQuery struct {
	Rounds []inputPair         // Rounds[j] = (self, sibling) of the running codeword at round j (unused at j=0)
	Aux    map[uint8]inputPair // Aux[j] = the pair of the level introduced at round j, if any (always present at j=0).
	Final  field.Ext           // the final-polynomial target for this query
}

// checkFolds verifies the FRI fold recurrence for every query against values
// the caller has already authenticated and reconstructed: pure arithmetic,
// no Merkle proof or row ever passes through it.
func checkFolds(p Params, resolved []resolvedQuery, foldAlphas []field.Ext, positions []int) error {
	for queryIdx, rq := range resolved {
		s := positions[queryIdx]
		xInv := domainPoint(p.domainsLight[0], s)
		xInv.Inverse(&xInv)

		for j := range p.numRounds() {
			self, sib := rq.Rounds[j].Self, rq.Rounds[j].Sibling

			// A level introduced at this round takes over as the primary
			// pair being folded (it already has the running codeword baked
			// in, see resolvedQuery.Aux).
			if levelPair, ok := rq.Aux[j]; ok {
				self, sib = levelPair.Self, levelPair.Sibling
			}

			// fold: (self + sib)/2 + alpha · (self - sib)/(2x)
			var sum, diff field.Ext
			sum.Add(&self, &sib)
			diff.Sub(&self, &sib)
			diff.MulByElement(&diff, &xInv)
			diff.Mul(&diff, &foldAlphas[j])
			sum.Add(&sum, &diff)
			sum.Halve()

			// The fold output must equal the queried leaf of the next layer (whose
			// position is base>>1 = s>>(j+1)); at the last round, the final polynomial.
			if j < p.numRounds()-1 {
				if !sum.Equal(&rq.Rounds[j+1].Self) {
					return fmt.Errorf("fri: pcs.Verify: query %d round %d: folded value mismatch with round %d leaf",
						queryIdx, j, j+1)
				}
			} else if !sum.Equal(&rq.Final) {
				return fmt.Errorf("fri: pcs.Verify: query %d round %d (final): folded value does not match FinalPoly",
					queryIdx, j)
			}

			xInv.Square(&xInv)
		}

		// A level at the boundary round numRounds() is authenticated but not
		// folded. Its batched DEEP quotient must evaluate identically at both
		// conjugate positions (Self == Sibling), which is equivalent to the
		// underlying polynomial being constant — i.e., all claims are satisfied.
		// The numRounds()==0 case is handled separately in pcs.Verify.
		if p.numRounds() > 0 {
			if pair, ok := rq.Aux[p.numRounds()]; ok {
				if !pair.Self.Equal(&pair.Sibling) {
					return fmt.Errorf("fri: pcs.Verify: query %d: boundary-round DEEP quotient is not constant",
						queryIdx)
				}
			}
		}
	}
	return nil
}

func checkQueryLayerShape(opening Branch, frontier []field.Octuplet, numLeaves, capDepth int) error {
	if err := checkBranchShape(opening, numLeaves, capDepth); err != nil {
		return err
	}
	if len(frontier) != 1<<capDepth {
		return fmt.Errorf("frontier has %d nodes, want %d", len(frontier), 1<<capDepth)
	}
	return nil
}

func checkBranchShape(b Branch, numLeaves, capDepth int) error {
	height := utils.Log2Ceil(numLeaves)
	if capDepth < 0 || capDepth > height {
		return fmt.Errorf("cap depth %d outside [0,%d]", capDepth, height)
	}
	want := height - capDepth
	if len(b.Siblings) != want {
		return fmt.Errorf("branch has %d siblings, want %d", len(b.Siblings), want)
	}
	if len(b.AuxSiblings) != want {
		return fmt.Errorf("branch has %d aux siblings, want %d", len(b.AuxSiblings), want)
	}
	return nil
}

// buildTreeExt builds the FRI Merkle tree over one folding layer: a complete
// binary tree whose leaves are the layer's extension elements (padded into
// octuplets). Unlike NewTree, which is the 3-ary multi-size builder, this is a
// plain power-of-two binary tree with no auxiliary leaves. Its nodes come from
// the octuplet pool and go back through [ProverState.Release].
func buildTreeExt(hash MerkleHash, layer []field.Ext) *Tree {
	n := len(layer)
	t := allocPooledTree(hash, n)
	bottom := t.Nodes[n-1:]
	parallel.Execute(n, func(start, end int) {
		for i := start; i < end; i++ {
			// The whole leaf is written: a pooled node holds stale limbs.
			var leaf field.Octuplet
			limbs := extLimbs(layer[i])
			copy(leaf[:6], limbs[:])
			bottom[i] = leaf
		}
	})
	t.buildLevels(nil)
	return t
}

// foldLayerInternally computes one step of the FRI split-and-fold routine on a
// codeword stored in bit-reversed order (the order produced by
// [RSEncoder.Encode] / [RSEncoder.EncodeExt]). In that layout the two conjugate
// evaluations of a fold, p(x) and p(-x), sit at the adjacent positions 2j and
// 2j+1, so the fold combines layer[2j] and layer[2j+1] into next[j]. The output
// is itself in bit-reversed order over the half-size domain, ready to be fed
// back into the next round. It comes from [field.ExtPool]; a caller done with
// it may release it there.
//
// The folding formula, writing x = g^i for the natural-order domain point of
// pair j (i.e. i = bitReverse(j) over the half-domain):
//
//	next[j] = (layer[2j] + layer[2j+1]) / 2 + alpha * (layer[2j] - layer[2j+1]) / (2x)
func foldLayerInternally(layer []field.Ext, alpha field.Ext, domain *fft.Domain) []field.Ext {

	// domain is the input layer's domain: its generator supplies the twiddles
	// g^{-i} for the conjugate pairs, so its cardinality matches len(layer) (the
	// half-size output uses this same domain, not its own).
	if int(domain.Cardinality) != len(layer) {
		panic("fri: foldLayerInternally: len(layer) != domain.Cardinality")
	}

	var (
		half        = len(layer) / 2
		next        = field.ExtPool.Get(half) // every pair is written below
		invTwiddles = foldTwiddles(domain)
	)

	// Pairs are independent: the fold is chunked across CPUs, each chunk one
	// VectorE6.FoldPairs. invTwiddles holds (2x)⁻¹, the factor it expects.
	parallel.Execute(half, func(start, end int) {
		extensions.VectorE6(next[start:end]).FoldPairs(layer[2*start:2*end], invTwiddles[start:end], &alpha)
	})

	return next
}

// foldTwiddles returns, for each pair j of a layer on domain, (1/2)·x⁻¹ where
// x = g^i is the pair's natural-order domain point: the powers g⁻ⁱ/2 in
// natural order, bit-reversed so that index j lines up with the bit-reversed
// layout of the layer. Built in parallel chunks, each from its own power.
func foldTwiddles(domain *fft.Domain) []field.Element {
	half := int(domain.Cardinality) / 2
	natural := make([]field.Element, half)
	parallel.Execute(half, func(start, end int) {
		var pow field.Element
		pow.ExpInt64(domain.GeneratorInv, int64(start))
		pow.Halve()
		for i := start; i < end; i++ {
			natural[i] = pow
			pow.Mul(&pow, &domain.GeneratorInv)
		}
	})
	twiddles := make([]field.Element, half)
	logHalf := bits.TrailingZeros(uint(half))
	parallel.Execute(half, func(start, end int) {
		for j := start; j < end; j++ {
			twiddles[j] = natural[bits.Reverse64(uint64(j))>>(64-logHalf)&uint64(half-1)]
		}
	})
	return twiddles
}

// octupletToExt converts an octuplet into a field extension. It expects its
// coordinates 6 and 7 to be zero.
func octupletToExt(o field.Octuplet) (field.Ext, error) {

	if !o[6].IsZero() || !o[7].IsZero() {
		return field.Ext{}, errors.New("octupletToExt: coordinates 6 and 7 must be zero")
	}

	var res field.Ext
	res.B0.A0 = o[0]
	res.B0.A1 = o[1]
	res.B1.A0 = o[2]
	res.B1.A1 = o[3]
	res.B2.A0 = o[4]
	res.B2.A1 = o[5]

	return res, nil
}

// extLimbs returns an extension's six base-field coordinates in the canonical
// order every Merkle leaf and octuplet packing uses. It is the single source
// of truth for that layout: writeRowElements, writeRowOpeningElements,
// leafLayout.writeRow, buildTreeExt, and mapExtToOctuplet all route through it,
// since a divergence here would silently break Merkle-root reconstruction.
func extLimbs(e field.Ext) [6]field.Element {
	return [6]field.Element{
		e.B0.A0, e.B0.A1,
		e.B1.A0, e.B1.A1,
		e.B2.A0, e.B2.A1,
	}
}

// mapExtToOctuplet converts a slice of field extensions into a slice of
// octuplets, packing each extension's six coordinates into the first six
// octuplet entries and leaving coordinates 6 and 7 zero. It is the slice-wise
// inverse of octupletToExt.
func mapExtToOctuplet(exts []field.Ext) []field.Octuplet {
	res := make([]field.Octuplet, len(exts))
	for i := range exts {
		limbs := extLimbs(exts[i])
		copy(res[i][:], limbs[:])
	}
	return res
}

// openRunningQueryExt builds the Merkle opening data for query index s across
// running extension folding levels. Input-tree openings are carried separately.
// Each fold halves the layer: s>>j is the bit-reversed position of the query in
// layer j.
func (st *ProverState) openRunningQueryExt(s int, capDepths []int) RunningQuery {
	if st.p.numRounds() <= 1 {
		return nil
	}
	q := make(RunningQuery, st.p.numRounds()-1)
	for j := uint8(1); j < st.p.numRounds(); j++ {
		q[j-1] = st.trees[j].OpenBranchToDepth(s>>j, capDepths[j])
	}
	return q
}

// inputPair is one fold round's conjugate values (self, sibling), whether
// resolved by PCS reconstruction (round 0, auxiliary levels) or decoded
// directly from a running FRI tree's leaf (every other round).
type inputPair struct {
	Self    field.Ext
	Sibling field.Ext
}

// deepInput is the level's EvalsAt call as a [DeepInput].
func (l Level) deepInput(groups []quotientGroup, alphaPow []field.Ext, alphaTop field.Ext, running []field.Ext, n int) *DeepInput {
	in := &DeepInput{N: n, AlphaTop: alphaTop, Running: running, DenomBaseInv: l.DenomBaseInv}
	if l.DenomBaseInv == nil && l.denoms != nil {
		in.DenomGen, in.DenomZeta, in.DenomLazy = l.denoms.gen, l.denoms.zeta, true
	}
	in.Groups = make([]DeepGroup, len(groups))
	for gi := range groups {
		g := &groups[gi]
		dg := DeepGroup{Columns: make([]DeepColumn, len(g.columns)), Points: make([]DeepPoint, len(g.points))}
		for i, c := range g.columns {
			col := &l.Columns[c]
			dg.Columns[i] = DeepColumn{AlphaPow: alphaPow[c], Device: col.Device, Base: col.EvalsBase, Ext: col.EvalsExt}
		}
		for i := range g.points {
			p := &g.points[i]
			dg.Points[i] = DeepPoint{Rot: p.rot, Scale: p.scale, Claim: p.combinedClaim}
		}
		in.Groups[gi] = dg
	}
	return in
}

// hostColumns reports whether every column of l has its codeword in host
// memory.
func (l Level) hostColumns() bool {
	for c := range l.Columns {
		if l.Columns[c].EvalsBase == nil && l.Columns[c].EvalsExt == nil {
			return false
		}
	}
	return true
}
