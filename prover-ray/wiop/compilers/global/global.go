package global

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"sync"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/polynomials"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/hugepage"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/parallel"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/internal/vecprog"
	"github.com/consensys/gnark-crypto/field/koalabear"
	"github.com/consensys/gnark-crypto/field/koalabear/extensions"
	"github.com/consensys/gnark-crypto/field/koalabear/fft"
	gutils "github.com/consensys/gnark-crypto/utils"
)

// Compile adds the global-quotient compilation pass to sys. It groups each
// module's vanishing constraints by their quotient ratio, commits to one set of
// extension-field quotient-share columns per (module, ratio) pair, and
// registers prover and verifier actions that carry out the PLONK quotient
// argument at a fresh random evaluation point.
//
// Two new rounds are appended to the system:
//   - quotientRound: holds the merging coin (per module) and the quotient
//     share columns.
//   - evalRound: holds the evaluation coin (per module), the evaluation-claim
//     cells for both witness columns and quotient shares, and the verifier
//     check.
//
// This compiler supports dynamic-size modules. The quotient ratio is computed
// from the expression's DegreeFactor() which doesn't require knowing the module
// size at compile time. Size-dependent data (FFT domains, annihilator inverses,
// cancellation cosets) is computed at runtime using RuntimeSize.
// MergeBuckets (prototype, GLOBAL_MERGE_BUCKETS=1) commits one set of
// maxRatio shares per module instead of one set per ratio bucket: the buckets'
// coin powers continue across buckets and their shares are summed, k-th into
// k-th, so the verifier checks one identity per module.
var MergeBuckets = os.Getenv("GLOBAL_MERGE_BUCKETS") != ""

func Compile(sys *wiop.System) {
	var hasWork bool
	for _, m := range sys.Modules {
		if len(m.Vanishings) > 0 {
			hasWork = true
			break
		}
	}
	if !hasWork {
		return
	}

	quotientRound := sys.NewRound()
	evalRound := sys.NewRound()
	compCtx := sys.Context.Childf("global-quotient")

	// The evaluation coin is shared across the entire compilation: every module
	// is opened at the same random point r. It lives in evalRound (after all
	// quotient share columns have been committed in quotientRound).
	evalCoin := evalRound.NewCoinField(compCtx.Childf("eval-coin"))

	quotient, eval := &QuotientProverAction{}, &EvalProverAction{}
	for i, m := range sys.Modules {
		if len(m.Vanishings) == 0 {
			continue
		}
		mCtx := compCtx.Childf("m%d", i)
		mq, les := compileModule(sys, m, mCtx, quotientRound, evalRound, evalCoin)
		// A module whose vanishings were all reduced by an earlier pass has no
		// bucket, hence no quotient to compute.
		if len(mq.buckets) > 0 {
			quotient.modules = append(quotient.modules, mq)
		}
		eval.lagrangeEvals = append(eval.lagrangeEvals, les...)
	}
	quotientRound.RegisterAction(quotient)
	evalRound.RegisterAction(eval)
}

// colViewKey is a map key for deduplicating column views (column + shift).
type colViewKey struct {
	id    wiop.ObjectID
	shift int
}

// rawBucket is an intermediate compilation description of one ratio bucket
// before runtime artefacts (domains, annihilator inverses, etc.) are built.
type rawBucket struct {
	ratio      int
	vanishings []*wiop.Vanishing
	shares     []*wiop.Column
}

// proverVanishingEntry bundles a Vanishing with the precomputed base-field
// evaluations of its cancellation polynomial on the module's cosets (see
// [moduleQuotient]). Only populated for static modules.
type proverVanishingEntry struct {
	v                 *wiop.Vanishing
	cancellationCoset []field.Element // length n*maxRatio; nil if no cancellation
}

// moduleQuotient holds what the prover needs to compute the quotient shares of
// one module's ratio buckets.
//
// The module's root columns, Lagrange selectors and cancellation polynomials
// are evaluated once, on the R = maxRatio small cosets of [cosetShifts], and
// shared by the buckets: a bucket of ratio r reads every (R/r)-th of them,
// since ω_{Rn}^{R/r} = ω_{rn} makes its cosets a subset. A column is only
// evaluated on the cosets that the buckets reading it need.
type moduleQuotient struct {
	m         *wiop.Module
	mergeCoin *wiop.CoinField
	buckets   []proverBucket
	maxRatio  int
	merged    []*wiop.Column // MergeBuckets: the module's maxRatio shares
	rootCols  []*wiop.Column // deduplicated root columns of every bucket
	colRatios []int          // per root column, the largest ratio of a bucket reading it

	// --- Static-module fields (nil for dynamic modules) ---
	smallDomain  *fft.Domain   // FFT domain of size n
	cosetDomains []*fft.Domain // size-n domains shifted to each of the maxRatio cosets
}

// proverBucket holds all compilation artefacts needed by the prover to compute
// the quotient shares for one ratio bucket.
//
// For static modules, size-dependent data (FFT domains, annihilator inverses,
// cancellation cosets) is precomputed at compile time. For dynamic modules,
// these fields are nil and the data is computed at runtime using RuntimeSize.
type proverBucket struct {
	ratio  int
	shares []*wiop.Column // quotient share columns (length = ratio)

	// --- Static-module fields (nil for dynamic modules) ---
	entries      []proverVanishingEntry // precomputed cancellation cosets
	cosetDomains []*fft.Domain          // size-n domains shifted to the bucket's own ratio cosets
	annInv       []field.Element        // 1/(g^n · ω_ratio^k − 1) for k = 0..ratio-1

	// --- Dynamic-module fields (nil for static modules) ---
	vanishings []*wiop.Vanishing // raw vanishings for runtime computation

	// Pre-allocated scratch slices populated by Plan; nil until Plan is called.
	// When non-nil, Run uses these instead of allocating fresh memory.
	scratchAgg []field.Ext // aggregate[j], length N = n*ratio
}

// VerifierBucket holds everything the verifier needs for one ratio bucket.
type VerifierBucket struct {
	Ratio          int
	Vanishings     []*wiop.Vanishing
	QuotientClaims []*wiop.Cell // Q_k(r) claim cells, length = ratio
}

// ---------------------------------------------------------------------------
// Module-level compilation
// ---------------------------------------------------------------------------

func compileModule(
	sys *wiop.System,
	m *wiop.Module,
	ctx *wiop.ContextFrame,
	quotientRound, evalRound *wiop.Round,
	evalCoin *wiop.CoinField,
) (*moduleQuotient, []*wiop.LagrangeEval) {
	// Static modules must be sized before compilation.
	if !m.IsDynamic() && !m.IsSized() {
		panic(fmt.Sprintf("wiop/compilers: static module %q must be sized before calling Compile", m.Context.Path()))
	}

	// --- Step 1: bucket vanishing constraints by ratio ---
	// Ratio is computed from DegreeFactor() which doesn't require knowing the
	// module size, allowing compilation to proceed for dynamic-size modules.
	// Vanishings already consumed by an earlier pass (e.g. localvanishing, which
	// marks the scalar input it lifts as reduced and registers a fresh
	// multi-valued replacement) are skipped here.
	ratioToEntries := make(map[int][]*wiop.Vanishing)
	var ratioOrder []int
	for _, v := range m.Vanishings {
		if v.IsReduced() {
			continue
		}
		r := computeRatio(v)
		if _, exists := ratioToEntries[r]; !exists {
			ratioOrder = append(ratioOrder, r)
		}
		ratioToEntries[r] = append(ratioToEntries[r], v)
		// The vanishing is folded into this module's quotient: mark it consumed
		// so the pipeline's final audit finds only queries no pass reduced.
		v.MarkAsReduced()
	}

	// --- Step 2: merging coin in quotientRound ---
	mergeCoin := quotientRound.NewCoinField(ctx.Childf("merge-coin"))

	// --- Step 3: declare quotient share columns (extension) per bucket ---
	rawBuckets := make([]rawBucket, 0, len(ratioOrder))
	var merged []*wiop.Column
	if MergeBuckets && len(ratioOrder) > 0 {
		R := slices.Max(ratioOrder)
		merged = make([]*wiop.Column, R)
		for k := range R {
			merged[k] = m.NewExtensionColumn(ctx.Childf("q-merged-s%d", k), quotientRound)
		}
	}
	for _, ratio := range ratioOrder {
		vs := ratioToEntries[ratio]
		var shares []*wiop.Column
		if merged != nil {
			shares = merged[:ratio]
		} else {
			shares = make([]*wiop.Column, ratio)
			for k := range ratio {
				shareCtx := ctx.Childf("q-r%d-s%d", ratio, k)
				shares[k] = m.NewExtensionColumn(shareCtx, quotientRound)
			}
		}
		rawBuckets = append(rawBuckets, rawBucket{ratio: ratio, vanishings: vs, shares: shares})
	}

	// --- Step 4: eval coin ---
	// The eval coin is shared across the whole compilation (created in Compile);
	// every module is opened at the same random evaluation point.

	// --- Step 5: collect all unique column views across all vanishings ---
	viewKeyToIdx := make(map[colViewKey]int)
	var views []*wiop.ColumnView
	for _, bkt := range rawBuckets {
		for _, v := range bkt.vanishings {
			for _, cv := range collectColumnViews(v.Expression) {
				key := colViewKey{id: cv.Column.Context.ID, shift: cv.ShiftingOffset}
				if _, exists := viewKeyToIdx[key]; !exists {
					viewKeyToIdx[key] = len(views)
					views = append(views, cv)
				}
			}
		}
	}

	// --- Step 6: claim cells for witness LagrangeEval (all extension, eval at ext point) ---
	witnessClaims := make([]*wiop.Cell, len(views))
	for i := range views {
		witnessClaims[i] = evalRound.NewCell(ctx.Childf("w-claim%d", i), true)
	}
	var witnessLagrangeEval *wiop.LagrangeEval
	if len(views) > 0 {
		witnessLagrangeEval = sys.NewLagrangeEvalFrom(
			ctx.Childf("witness-eval"),
			views,
			evalCoin,
			witnessClaims,
		)
	}

	// --- Step 7: LagrangeEvals for quotient shares ---
	allLagrangeEvals := make([]*wiop.LagrangeEval, 0)
	if witnessLagrangeEval != nil {
		allLagrangeEvals = append(allLagrangeEvals, witnessLagrangeEval)
	}
	quotientBucketClaims := make([][]*wiop.Cell, len(rawBuckets))
	var mergedClaims []*wiop.Cell
	if merged != nil {
		shareViews := make([]*wiop.ColumnView, len(merged))
		mergedClaims = make([]*wiop.Cell, len(merged))
		for k, c := range merged {
			shareViews[k] = c.View()
			mergedClaims[k] = evalRound.NewCell(ctx.Childf("q-claim-merged-s%d", k), true)
		}
		allLagrangeEvals = append(allLagrangeEvals, sys.NewLagrangeEvalFrom(ctx.Childf("q-eval-merged"), shareViews, evalCoin, mergedClaims))
	}
	for i, bkt := range rawBuckets {
		if merged != nil {
			quotientBucketClaims[i] = mergedClaims[:bkt.ratio]
			continue
		}
		shareViews := make([]*wiop.ColumnView, bkt.ratio)
		claimsForBucket := make([]*wiop.Cell, bkt.ratio)
		for k, shareCol := range bkt.shares {
			shareViews[k] = shareCol.View()
			claimsForBucket[k] = evalRound.NewCell(ctx.Childf("q-claim-r%d-s%d", bkt.ratio, k), true)
		}
		qLE := sys.NewLagrangeEvalFrom(
			ctx.Childf("q-eval%d", i),
			shareViews,
			evalCoin,
			claimsForBucket,
		)
		allLagrangeEvals = append(allLagrangeEvals, qLE)
		quotientBucketClaims[i] = claimsForBucket
	}

	// --- Step 8: build the module's prover data ---
	// For static modules, precompute size-dependent data (FFT domains, annihilator
	// inverses, cancellation cosets). For dynamic modules, defer to runtime. The
	// prover actions, one per round for all modules, are registered by Compile.
	mq := buildModuleQuotient(rawBuckets, m, mergeCoin)
	mq.merged = merged

	// --- Step 9: register verifier action ---
	vBuckets := make([]VerifierBucket, len(rawBuckets))
	for i, bkt := range rawBuckets {
		vBuckets[i] = VerifierBucket{
			Ratio:          bkt.ratio,
			Vanishings:     bkt.vanishings,
			QuotientClaims: quotientBucketClaims[i],
		}
	}
	evalRound.RegisterVerifierAction(&Verifier{
		Module:        m,
		MergeCoin:     mergeCoin,
		EvalCoin:      evalCoin,
		WitnessViews:  views,
		WitnessClaims: witnessClaims,
		viewKeyToIdx:  viewKeyToIdx,
		Buckets:       vBuckets,
		Merged:        mergedClaims,
	})
	return mq, allLagrangeEvals
}

// buildModuleQuotient gathers the module's root columns and constructs the
// prover buckets from the raw bucket descriptions. For static modules,
// size-dependent data (FFT domains, annihilator inverses, cancellation cosets)
// is precomputed. For dynamic modules, these are left nil and computed at
// runtime using RuntimeSize.
func buildModuleQuotient(rawBuckets []rawBucket, m *wiop.Module, mergeCoin *wiop.CoinField) *moduleQuotient {
	q := &moduleQuotient{m: m, mergeCoin: mergeCoin, buckets: make([]proverBucket, len(rawBuckets))}

	// Collect deduplicated root columns from all expressions, with the largest
	// ratio of a bucket reading each.
	colIdx := make(map[wiop.ObjectID]int)
	for _, bkt := range rawBuckets {
		q.maxRatio = max(q.maxRatio, bkt.ratio)
		for _, v := range bkt.vanishings {
			for _, col := range collectRootColumns(v.Expression) {
				i, ok := colIdx[col.Context.ID]
				if !ok {
					i = len(q.rootCols)
					colIdx[col.Context.ID] = i
					q.rootCols = append(q.rootCols, col)
					q.colRatios = append(q.colRatios, 0)
				}
				q.colRatios[i] = max(q.colRatios[i], bkt.ratio)
			}
		}
	}

	var (
		n       int
		cancels *cancellationCosets
	)
	if !m.IsDynamic() && len(rawBuckets) > 0 {
		n = m.Size()
		q.smallDomain = cachedDomain(n, nil)
		q.cosetDomains = newCosetDomains(n, q.maxRatio)
		cancels = newCancellationCosets(n, n*q.maxRatio)
	}

	for i, bkt := range rawBuckets {
		pb := proverBucket{ratio: bkt.ratio, shares: bkt.shares}
		if m.IsDynamic() {
			// Dynamic module: store vanishings for runtime computation.
			pb.vanishings = bkt.vanishings
		} else {
			// Static module: precompute size-dependent data.
			pb.cosetDomains = newCosetDomains(n, bkt.ratio)

			// Precompute annihilator inverses: 1/(g^n · ω_ratio^k − 1) for k=0..ratio-1.
			pb.annInv = annihilatorInverses(n, bkt.ratio)

			// Precompute cancellation polynomial coset evaluations.
			pb.entries = make([]proverVanishingEntry, len(bkt.vanishings))
			for j, v := range bkt.vanishings {
				pb.entries[j] = proverVanishingEntry{
					v:                 v,
					cancellationCoset: cancels.get(v.CancelledPositions),
				}
			}
		}
		q.buckets[i] = pb
	}
	return q
}

// computeCancellationCoset returns the base-field evaluation of the
// cancellation polynomial C(X) = Π_{k ∈ cancelled} (X − ω_n^{norm(k)}) at
// all N = n·ratio coset points, in the coset-major layout of [cosetShifts].
// Returns nil when there are no cancelled positions.
func computeCancellationCoset(cancelled []int, n, N int) []field.Element {
	if len(cancelled) == 0 {
		return nil
	}

	// Compute the roots ω_n^{norm(k)} for each cancelled position.
	omega := field.RootOfUnityBy(n)
	roots := make([]field.Element, len(cancelled))
	for i, pos := range cancelled {
		k := pos
		if k < 0 {
			k = n + pos
		}
		roots[i].ExpInt64(omega, int64(k))
	}

	// Evaluate the product at every coset point. Points are independent, so
	// each worker starts from its own point and walks the layout.
	shifts := cosetShifts(n, N/n)
	cVals := field.BasePool.Get(N) // every entry is written below
	parallel.Execute(N, func(start, end int) {
		pt := newCosetWalk(shifts, n, start)
		for t := start; t < end; t++ {
			var prod field.Element
			prod.SetOne()
			for _, root := range roots {
				var diff field.Element
				diff.Sub(&pt.x, &root)
				prod.Mul(&prod, &diff)
			}
			cVals[t] = prod
			pt.next()
		}
	})
	return cVals
}

// cosetWalk enumerates the points x_t of the coset-major layout of
// [cosetShifts] from a given t, one field multiplication per step.
type cosetWalk struct {
	shifts []field.Element
	omega  field.Element // ω_n
	n      int
	k, i   int // x = shifts[k]·ω_n^i
	x      field.Element
}

func newCosetWalk(shifts []field.Element, n, t int) *cosetWalk {
	w := &cosetWalk{shifts: shifts, omega: field.RootOfUnityBy(n), n: n, k: t / n, i: t % n}
	if w.k < len(shifts) {
		w.x.ExpInt64(w.omega, int64(w.i))
		w.x.Mul(&w.x, &shifts[w.k])
	}
	return w
}

func (w *cosetWalk) next() {
	w.i++
	if w.i < w.n {
		w.x.Mul(&w.x, &w.omega)
		return
	}
	w.i = 0
	w.k++
	if w.k < len(w.shifts) {
		w.x = w.shifts[w.k]
	}
}

// cancellationCosets memoises [computeCancellationCoset] per set of cancelled
// positions for one (n, N): the vanishings of a bucket mostly cancel the same
// few rows, and each coset is N elements long. The cosets are only read.
type cancellationCosets struct {
	n, N  int
	byKey map[string][]field.Element
}

func newCancellationCosets(n, N int) *cancellationCosets {
	return &cancellationCosets{n: n, N: N, byKey: make(map[string][]field.Element)}
}

// release returns the cosets to the field pool.
func (c *cancellationCosets) release() {
	for _, v := range c.byKey {
		field.BasePool.Put(v)
	}
	c.byKey = nil
}

func (c *cancellationCosets) get(cancelled []int) []field.Element {
	if len(cancelled) == 0 {
		return nil
	}
	key := fmt.Sprint(cancelled)
	if v, ok := c.byKey[key]; ok {
		return v
	}
	v := computeCancellationCoset(cancelled, c.n, c.N)
	c.byKey[key] = v
	return v
}

// computeLagrangeSelectorCoset returns the base-field evaluation of the
// Lagrange selector polynomial
//
//	L_p(X) = ω^p · (X^n − 1) / (n · (X − ω^p))
//
// at all N = n·ratio coset points, in the coset-major layout of
// [cosetShifts], where ω = RootOfUnityBy(n) and p is `position` normalised
// into [0, n). This is the polynomial that [wiop.LagrangeSelector] represents
// (1 at row p, 0 elsewhere on the domain); the same closed form is used
// pointwise by [wiop.LagrangeSelector.EvaluateOutOfDomain].
//
// The denominator never vanishes: a coset point is never a pure n-th root of
// unity, so X − ω^p ≠ 0.
func computeLagrangeSelectorCoset(position, n, N int) []field.Element {
	// Normalise the anchor into [0, n).
	p := ((position % n) + n) % n

	omega := field.RootOfUnityBy(n)
	var omegaP field.Element
	omegaP.ExpInt64(omega, int64(p))

	// Constant numerator coefficient ω^p / n.
	var nInv field.Element
	nInv.SetUint64(uint64(n))
	nInv.Inverse(&nInv)
	var numCoef field.Element
	numCoef.Mul(&omegaP, &nInv)

	// x^n − 1 is constant on each small coset: x^n = s_k^n.
	shifts := cosetShifts(n, N/n)
	num := make([]field.Element, len(shifts))
	var one field.Element
	one.SetOne()
	for k := range shifts {
		num[k].ExpInt64(shifts[k], int64(n))
		num[k].Sub(&num[k], &one)
		num[k].Mul(&num[k], &numCoef)
	}

	// Points are independent, so each worker starts from its own point and
	// inverts its own chunk of denominators.
	res := field.BasePool.Get(N) // every entry is written below
	parallel.Execute(N, func(start, end int) {
		m := end - start
		denom := make([]field.Element, m) // x_t − ω^p
		pt := newCosetWalk(shifts, n, start)
		for t := range m {
			denom[t].Sub(&pt.x, &omegaP)
			pt.next()
		}

		invDenom := make([]field.Element, m)
		field.VecBatchInvBase(invDenom, denom)

		for t := range m {
			res[start+t].Mul(&num[(start+t)/n], &invDenom[t])
		}
	})
	return res
}

// collectLagrangeSelectorPositions records the Position of every
// [wiop.LagrangeSelector] leaf reachable from expr into out.
func collectLagrangeSelectorPositions(expr wiop.Expression, out map[int]struct{}) {
	walkLeaves(expr, func(leaf wiop.Expression) {
		if ls, ok := leaf.(*wiop.LagrangeSelector); ok {
			out[ls.Position] = struct{}{}
		}
	})
}

// bktVanishings returns the Vanishing constraints of a bucket, regardless of
// whether it is a static bucket (size-dependent data precomputed into entries)
// or a dynamic bucket (raw vanishings deferred to runtime).
func bktVanishings(bkt *proverBucket) []*wiop.Vanishing {
	if bkt.entries != nil {
		vs := make([]*wiop.Vanishing, len(bkt.entries))
		for i, e := range bkt.entries {
			vs[i] = e.v
		}
		return vs
	}
	return bkt.vanishings
}

// ---------------------------------------------------------------------------
// Prover actions
// ---------------------------------------------------------------------------

// QuotientProverAction computes the quotient share columns of every module. It
// runs in quotientRound. Modules are independent, so they run concurrently,
// largest first: the many small modules fill the CPUs that the large ones
// leave idle.
type QuotientProverAction struct {
	modules []*moduleQuotient
}

// Plan pre-allocates scratch buffers for each ratio bucket from the planning
// arena. For static modules, Run uses these slices instead of allocating fresh
// memory on every invocation. For dynamic modules, this is a no-op since the
// size isn't known until runtime.
func (a *QuotientProverAction) Plan(ctx *wiop.PlanningContext) {
	for _, q := range a.modules {
		if q.m.IsDynamic() {
			continue // Size not known at plan time for dynamic modules.
		}
		n := q.m.Size()
		for i := range q.buckets {
			bkt := &q.buckets[i]
			bkt.scratchAgg = ctx.AllocExt(n * bkt.ratio)
		}
	}
}

// shareSink receives a computed quotient share column.
type shareSink func(col *wiop.Column, share []field.Ext)

// assignShare is the [shareSink] assigning the share to the runtime.
func assignShare(rt *wiop.Runtime) shareSink {
	return func(col *wiop.Column, share []field.Ext) {
		rt.AssignColumn(col, &wiop.ConcreteVector{Plain: field.VecFromExt(share)})
	}
}

// quotientAccel, when set, computes the quotient of a module in place of
// [moduleQuotient.run], with the same results. It is set once, at init, by
// an accelerated backend (see quotient_gpu.go, `gpu` build tag) and never
// changes afterwards.
var quotientAccel func(q *moduleQuotient, rt *wiop.Runtime, sink shareSink)

// quotientAccelFlush, set with quotientAccel, completes the host copies of
// the shares quotientAccel handed to its sink: they may be filled in the
// background until it returns.
var quotientAccelFlush func()

// Run computes and assigns the quotient share columns of every module.
func (a *QuotientProverAction) Run(rt *wiop.Runtime) {
	cost := make([]int, len(a.modules))
	for i, q := range a.modules {
		cost[i] = q.m.RuntimeSize(rt) * q.maxRatio * len(q.rootCols)
	}
	if quotientAccel != nil {
		// One device: the modules run in turn, largest first.
		order := make([]int, len(a.modules))
		for i := range order {
			order[i] = i
		}
		slices.SortStableFunc(order, func(x, y int) int { return cost[y] - cost[x] })
		for _, i := range order {
			quotientAccel(a.modules[i], rt, assignShare(rt))
		}
		quotientAccelFlush()
		return
	}
	parallel.ExecuteLargestFirst(cost, func(i, _ int) { a.modules[i].run(rt, assignShare(rt)) })
}

// run computes the quotient polynomial of the module's buckets and hands
// their share columns to sink. For static modules, uses precomputed domains
// and scratch buffers. For dynamic modules, computes size-dependent data at
// runtime using RuntimeSize.
func (q *moduleQuotient) run(rt *wiop.Runtime, sink shareSink) {
	n := q.m.RuntimeSize(rt)

	if !q.m.IsDynamic() && n != q.m.Size() {
		panic(fmt.Sprintf(
			"wiop/compilers: global quotient prover action called with runtime size %d but module size is %d",
			n,
			q.m.Size(),
		))
	}
	coinExt := rt.GetCoinValue(q.mergeCoin).Ext
	R := q.maxRatio

	// The domains depend only on the size and the shift, so for a dynamic
	// module they are served by [cachedDomain], shared across buckets and
	// proofs.
	smallDomain, cosetDomains := q.smallDomain, q.cosetDomains
	if smallDomain == nil {
		smallDomain = cachedDomain(n, nil)
		cosetDomains = newCosetDomains(n, R)
	}

	// --- Evaluate all root columns on the cosets ---
	// cosetEvals[colID] holds a base-field column's evaluations,
	// cosetEvalsExt[colID] an extension-field column's. A column populates
	// exactly one of the two maps; expression evaluators dispatch on
	// Column.IsExtension.
	cosetEvals, cosetEvalsExt := evalColumnsOnCosets(rt, q.m, q.rootCols, q.colRatios, smallDomain, cosetDomains)

	// --- Evaluate every distinct Lagrange selector on the cosets ---
	// Selectors are not committed columns: they are computed in closed form.
	// selectorCosets[position][t] = L_position(x_t).
	selectorPositions := make(map[int]struct{})
	for i := range q.buckets {
		for _, v := range bktVanishings(&q.buckets[i]) {
			collectLagrangeSelectorPositions(v.Expression, selectorPositions)
		}
	}
	selectorCosets := make(map[int][]field.Element, len(selectorPositions))
	for pos := range selectorPositions {
		selectorCosets[pos] = computeLagrangeSelectorCoset(pos, n, n*R)
	}

	// Dynamic module: compute cancellation cosets at runtime, once per
	// distinct set of cancelled positions in the module.
	var cancels *cancellationCosets
	if q.m.IsDynamic() {
		cancels = newCancellationCosets(n, n*R)
		defer cancels.release()
	}

	// The module's tables only serve its buckets: they go back to the field
	// pools for the next module and proof once the shares are assigned.
	defer func() {
		for _, v := range cosetEvals {
			field.BasePool.Put(v)
		}
		for _, v := range cosetEvalsExt {
			field.ExtPool.Put(v)
		}
		for _, v := range selectorCosets {
			field.BasePool.Put(v)
		}
	}()

	var coinPow field.Ext
	coinPow.SetOne()
	var mergedShares [][][]field.Ext
	for _, bkt := range q.buckets {
		ratio := bkt.ratio
		N := n * ratio
		if q.merged == nil {
			coinPow.SetOne()
		}

		// The bucket's own cosets, to interpolate its shares, and annihilator
		// inverses.
		bucketDomains, annInv := bkt.cosetDomains, bkt.annInv
		if bucketDomains == nil {
			bucketDomains = newCosetDomains(n, ratio)
			annInv = annihilatorInverses(n, ratio)
		}

		// --- Compute the aggregate extension-field polynomial on the cosets ---
		// aggregate[t] = Σ_i coin^i · P_i(x_t) · C_i(x_t)
		//
		// Reuse scratchAgg if Plan was called; it may contain stale data from
		// the previous proof run, so clear it before use as an accumulator.
		aggregate := bkt.scratchAgg
		pooled := len(aggregate) < N
		if pooled {
			aggregate = field.ExtPool.Get(N)
		}
		clear(aggregate[:N])

		// Every vanishing expression is lowered into one program, its leaves
		// reading the bucket's coset tables. The program runs over blocks of
		// coset points in parallel, reading every (R/ratio)-th of the module's
		// cosets, then divides by the annihilator (x^n − 1), whose inverse on
		// the bucket's coset k is annInv[k].
		b := vecprog.NewBuilder()
		leaf := func(expr wiop.Expression) int {
			switch e := expr.(type) {
			case *wiop.ColumnView:
				// A shift s reads the point x_t·ω_n^s, in the same small coset
				// as x_t (see [cosetShifts]).
				offset := ((e.ShiftingOffset % n) + n) % n
				if e.Column.IsExtension {
					return b.Ext(cosetEvalsExt[e.Column.Context.ID], offset)
				}
				return b.Base(cosetEvals[e.Column.Context.ID], offset)
			case *wiop.LagrangeSelector:
				return b.Base(selectorCosets[e.Position], 0)
			}
			panic(fmt.Sprintf("wiop/compilers: unsupported expression type %T in the quotient", expr))
		}
		// One lowering for the whole bucket: a subexpression shared between
		// its vanishings is lowered once.
		lowering := wiop.NewExpressionLowering(rt, b, leaf)
		accumulate := func(v *wiop.Vanishing, cancellation []field.Element) {
			b.Accumulate(lowering.Lower(v.Expression), cancellation, coinPow)
			coinPow.Mul(&coinPow, &coinExt)
		}
		if bkt.entries != nil {
			for _, entry := range bkt.entries {
				accumulate(entry.v, entry.cancellationCoset)
			}
		} else {
			for _, v := range bkt.vanishings {
				accumulate(v, cancels.get(v.CancelledPositions))
			}
		}
		b.Compile(n, ratio, R/ratio).Run(aggregate[:N], annInv, 0)

		// --- Interpolate the quotient into its shares ---
		shares := cosetsToShares(aggregate[:N], smallDomain, bucketDomains)
		if q.merged != nil {
			mergedShares = append(mergedShares, shares)
		} else {
			for k, share := range shares {
				sink(bkt.shares[k], share)
			}
		}
		if pooled {
			field.ExtPool.Put(aggregate)
		}
	}
	if q.merged != nil {
		// Sum the buckets' shares k-th into k-th, into the widest bucket's.
		widest := 0
		for i, sh := range mergedShares {
			if len(sh) > len(mergedShares[widest]) {
				widest = i
			}
		}
		acc := mergedShares[widest]
		parallel.Execute(n, func(start, end int) {
			for i, sh := range mergedShares {
				if i == widest {
					continue
				}
				for k, share := range sh {
					field.VecAddExtExt(acc[k][start:end], acc[k][start:end], share[start:end])
				}
			}
		})
		for k, share := range acc {
			sink(q.merged[k], share)
		}
	}
}

// cosetShifts returns the shifts s_k = g·ω_N^k, k < ratio, of the small cosets
// s_k·H_n whose union is the large coset g·H_N, N = n·ratio, where g is the
// multiplicative generator. The quotient handles g·H_N one small coset at a
// time: a coset table is laid out coset-major, entry t = k·n + i holding the
// value at x_t = s_k·ω_n^i (the large-coset point of index i·ratio + k).
//
// The layout turns every large-coset FFT into ratio independent size-n coset
// FFTs, so nothing is zero-padded or bit-reversed at size N; a column shift
// by s rows stays inside each small coset (x_t·ω_n^s); and x_t^n = s_k^n only
// depends on the coset, so the annihilator is constant per coset.
func cosetShifts(n, ratio int) []field.Element {
	var g field.Element
	g.SetUint64(field.MultiplicativeGen)
	omegaN := field.RootOfUnityBy(n * ratio)
	shifts := make([]field.Element, ratio)
	shifts[0] = g
	for k := 1; k < ratio; k++ {
		shifts[k].Mul(&shifts[k-1], &omegaN)
	}
	return shifts
}

// newCosetDomains returns the size-n FFT domains shifted to each small coset
// of [cosetShifts].
func newCosetDomains(n, ratio int) []*fft.Domain {
	shifts := cosetShifts(n, ratio)
	domains := make([]*fft.Domain, ratio)
	for k := range shifts {
		domains[k] = cachedDomain(n, &shifts[k])
	}
	return domains
}

// domainKey identifies an FFT domain by its size and shift.
type domainKey struct {
	n     int
	shift field.Element
}

// domainCache holds every FFT domain the quotient has built, for the life of
// the process: gnark's domain cache only keeps weak references, which a
// garbage collection between two proofs drops. The domains only depend on
// (size, shift), of which a system has a handful per module size.
var domainCache sync.Map // domainKey -> *fft.Domain

// cachedDomain returns the size-n domain with the given shift (the default
// multiplicative generator when nil), building it once per process.
func cachedDomain(n int, shift *field.Element) *fft.Domain {
	key := domainKey{n: n}
	opts := []fft.DomainOption{}
	if shift != nil {
		key.shift = *shift
		opts = append(opts, fft.WithShift(*shift))
	}
	if d, ok := domainCache.Load(key); ok {
		return d.(*fft.Domain)
	}
	d, _ := domainCache.LoadOrStore(key, fft.NewDomain(uint64(n), opts...))
	return d.(*fft.Domain)
}

// cosetTableCache holds, per cached coset domain, its shift powers
// s^0, …, s^{n-1} in bit-reversed order: the coset scaling of an FFT(DIT),
// whose input is bit-reversed.
//
// fft.NewDomain already precomputes this table (cosetTableBitReversed, for
// Cardinality ≤ 2^22), but gnark-crypto does not export it, so this keeps a
// second copy. Drop the cache once an accessor such as
// CosetTableBitReversed() is exported upstream.
var cosetTableCache sync.Map // *fft.Domain -> []field.Element

// bitReversedCosetTable returns d's shift powers in bit-reversed order,
// building them once per domain.
func bitReversedCosetTable(d *fft.Domain) []field.Element {
	if t, ok := cosetTableCache.Load(d); ok {
		return t.([]field.Element)
	}
	t := make([]field.Element, d.Cardinality)
	fft.BuildExpTable(d.FrMultiplicativeGen, t)
	gutils.BitReverse(t)
	got, _ := cosetTableCache.LoadOrStore(d, t)
	return got.([]field.Element)
}

// annihilatorInverses returns 1/(x^n − 1) on each small coset of
// [cosetShifts], where x^n = s_k^n = g^n·ω_ratio^k is constant.
func annihilatorInverses(n, ratio int) []field.Element {
	annInv := make([]field.Element, ratio)
	field.VecBatchInvBase(annInv, polynomials.EvalXnMinusOneOnCoset(n, n*ratio))
	return annInv
}

// evalColumnsOnCosets evaluates every column of cols on the R small cosets of
// cosetDomains, in the coset-major layout of [cosetShifts]. Column c is only
// evaluated on the cosets a bucket of ratio colRatios[c] reads, every
// (R/colRatios[c])-th; its other slots are left unwritten, holding stale
// pool data, and no bucket reads them. A column is interpolated once on H_n,
// its coefficients being shared by every coset, then evaluated by one size-n
// coset FFT per coset, written straight into the coset's contiguous slot.
// Both steps are spread over the CPUs: columns, then (column, coset) pairs, so
// a module with few tall columns keeps every CPU busy; the FFTs share out
// what is left of the CPUs, at least one each.
func evalColumnsOnCosets(
	rt *wiop.Runtime,
	m *wiop.Module,
	cols []*wiop.Column,
	colRatios []int,
	smallDomain *fft.Domain,
	cosetDomains []*fft.Domain,
) (map[wiop.ObjectID][]field.Element, map[wiop.ObjectID][]field.Ext) {
	var (
		n         = int(smallDomain.Cardinality)
		ratio     = len(cosetDomains)
		cpus      = runtime.GOMAXPROCS(0)
		baseEvals = make([][]field.Element, len(cols))
		extEvals  = make([][]field.Ext, len(cols))
	)

	// Interpolation: the coefficients land, bit-reversed, in coset 0's slot.
	tasks := max(1, cpus/max(1, len(cols)))
	parallel.ExecuteDynamic(len(cols), func(c int) {
		col := cols[c]
		cv := rt.GetColumnAssignment(col)
		if col.IsExtension {
			// Pooled: every coset slot read later is written below.
			vals := field.ExtPool.Get(n * ratio)
			writeColumnExt(cv, m.Padding, vals[:n])
			smallDomain.FFTInverseExt6(vals[:n], fft.DIF, fft.WithNbTasks(tasks))
			extEvals[c] = vals
			return
		}
		if !cv.Plain.IsBase() {
			panic(fmt.Sprintf(
				"wiop/compilers: global quotient does not support extension-field data in base column %q",
				col.Context.Path(),
			))
		}
		vals := field.BasePool.Get(n * ratio)
		writeColumnBase(cv, m.Padding, vals[:n])
		smallDomain.FFTInverse(vals[:n], fft.DIF, fft.WithNbTasks(tasks))
		baseEvals[c] = vals
	})

	// Evaluation: coset k > 0 reads the coefficients from coset 0's slot
	// before coset 0 is evaluated in place, in a second pass. FFT(DIT) takes
	// the bit-reversed coefficients and returns the natural order. The coset
	// shift is applied while moving the coefficients into the slot
	// (dst = coefs ⊙ shift-powers, bit-reversed), so the FFT runs without
	// OnCoset and the coefficients are not first copied.
	evalOn := func(c, k, tasks int) {
		shifts := bitReversedCosetTable(cosetDomains[k])
		if v := extEvals[c]; v != nil {
			dst := v[k*n : (k+1)*n]
			parallel.ExecuteWithNbTasks(n, tasks, func(start, end int) {
				extensions.VectorE6(dst[start:end]).MulByElement(v[start:end], shifts[start:end])
			})
			cosetDomains[k].FFTExt6(dst, fft.DIT, fft.WithNbTasks(tasks))
			return
		}
		v := baseEvals[c]
		dst := v[k*n : (k+1)*n]
		parallel.ExecuteWithNbTasks(n, tasks, func(start, end int) {
			koalabear.Vector(dst[start:end]).Mul(v[start:end], shifts[start:end])
		})
		cosetDomains[k].FFT(dst, fft.DIT, fft.WithNbTasks(tasks))
	}
	type item struct{ c, k int }
	items := make([]item, 0, len(cols)*(ratio-1))
	for c := range cols {
		step := ratio / colRatios[c]
		for k := step; k < ratio; k += step {
			items = append(items, item{c, k})
		}
	}
	tasks = max(1, cpus/max(1, len(items)))
	parallel.ExecuteDynamic(len(items), func(i int) { evalOn(items[i].c, items[i].k, tasks) })
	tasks = max(1, cpus/max(1, len(cols)))
	parallel.ExecuteDynamic(len(cols), func(c int) { evalOn(c, 0, tasks) })

	cosetEvals := make(map[wiop.ObjectID][]field.Element, len(cols))
	cosetEvalsExt := make(map[wiop.ObjectID][]field.Ext, len(cols))
	for i, col := range cols {
		if col.IsExtension {
			cosetEvalsExt[col.Context.ID] = extEvals[i]
		} else {
			cosetEvals[col.Context.ID] = baseEvals[i]
		}
	}
	return cosetEvals, cosetEvalsExt
}

// writeColumnBase writes cv down as its len(out) rows on H_n, padded as the
// module pads (see [wiop.ConcreteVector.ElementAtN]). The data must be
// base-field.
func writeColumnBase(cv *wiop.ConcreteVector, padding wiop.PaddingDirection, out []field.Element) {
	plain := cv.Plain.AsBase()
	switch padding {
	case wiop.PaddingDirectionLeft:
		gap := len(out) - len(plain)
		if gap < 0 {
			copy(out, plain[-gap:])
			return
		}
		field.VecFillBase(out[:gap], cv.Padding)
		copy(out[gap:], plain)
	case wiop.PaddingDirectionRight:
		k := copy(out, plain)
		field.VecFillBase(out[k:], cv.Padding)
	default:
		copy(out, plain[:len(out)])
	}
}

// writeColumnExt is [writeColumnBase] into the extension field, lifting
// base-field data and padding.
func writeColumnExt(cv *wiop.ConcreteVector, padding wiop.PaddingDirection, out []field.Ext) {
	n := len(out)
	start, plainLen := 0, cv.Plain.Len() // rows [start, start+plainLen) hold data
	switch padding {
	case wiop.PaddingDirectionLeft:
		start = n - plainLen
		field.VecFillExt(out[:max(start, 0)], field.Lift(cv.Padding))
	case wiop.PaddingDirectionRight:
		field.VecFillExt(out[min(plainLen, n):], field.Lift(cv.Padding))
	default:
		plainLen = n
	}
	skip := max(-start, 0) // a Left plain longer than n keeps its last n rows
	data := out[max(start, 0):min(start+plainLen, n)]
	if cv.Plain.IsBase() {
		for i, v := range cv.Plain.AsBase()[skip : skip+len(data)] {
			data[i] = field.Lift(v)
		}
		return
	}
	copy(data, cv.Plain.AsExt()[skip:skip+len(data)])
}

// cosetsToShares interpolates the quotient Q, given by its evaluations on the
// small cosets in the coset-major layout of [cosetShifts], into its ratio
// shares in Lagrange form on H_n, Q = Σ_m X^{mn}·Q_m (share m holds the
// coefficients α_{mn..mn+n-1} of Q).
//
// With s_k^n = g^n·ω_ratio^k, the size-n interpolation on coset k yields
// β_k[r] = Σ_m α_{mn+r}·(g^n·ω_ratio^k)^m, so α_{mn+r} = g^{-nm}·(1/ratio)·
// Σ_k ω_ratio^{-km}·β_k[r] is a size-ratio inverse DFT across the cosets. The
// interpolations leave r bit-reversed, which is the order each share's final
// FFT(DIT) expects. agg is overwritten.
func cosetsToShares(agg []field.Ext, smallDomain *fft.Domain, cosetDomains []*fft.Domain) [][]field.Ext {
	var (
		n     = int(smallDomain.Cardinality)
		ratio = len(cosetDomains)
		tasks = max(1, runtime.GOMAXPROCS(0)/ratio)
	)
	parallel.ExecuteWithNbTasks(ratio, ratio, func(start, end int) {
		for k := start; k < end; k++ {
			cosetDomains[k].FFTInverseExt6(agg[k*n:(k+1)*n], fft.DIF, fft.OnCoset(), fft.WithNbTasks(tasks))
		}
	})

	// coefs[m][k] = g^{-nm}·ω_ratio^{-km}/ratio, with ω_ratio = ω_N^n.
	var g, gInvN, omegaInv, ratioInv field.Element
	g.SetUint64(field.MultiplicativeGen)
	gInvN.ExpInt64(g, int64(n))
	gInvN.Inverse(&gInvN)
	omegaInv.ExpInt64(field.RootOfUnityBy(n*ratio), int64(n))
	omegaInv.Inverse(&omegaInv)
	ratioInv.SetUint64(uint64(ratio))
	ratioInv.Inverse(&ratioInv)
	coefs := make([][]field.Element, ratio)
	var rowScale field.Element // g^{-nm}/ratio
	rowScale.Set(&ratioInv)
	for m := range coefs {
		coefs[m] = make([]field.Element, ratio)
		var step field.Element // ω_ratio^{-m}
		step.ExpInt64(omegaInv, int64(m))
		coefs[m][0] = rowScale
		for k := 1; k < ratio; k++ {
			coefs[m][k].Mul(&coefs[m][k-1], &step)
		}
		rowScale.Mul(&rowScale, &gInvN)
	}

	shares := make([][]field.Ext, ratio)
	parallel.ExecuteWithNbTasks(ratio, ratio, func(start, end int) {
		for m := start; m < end; m++ {
			shares[m] = make([]field.Ext, n)
			hugepage.Advise(shares[m])
		}
	})
	// share_m = Σ_k coefs[m][k]·β_k, one ScalarMulByElement + Add pass per k.
	parallel.Execute(n, func(start, end int) {
		tmp := extensions.VectorE6(field.ExtPool.Get(end - start))
		for m, share := range shares {
			s := extensions.VectorE6(share[start:end])
			s.ScalarMulByElement(agg[start:end], &coefs[m][0])
			for k := 1; k < ratio; k++ {
				tmp.ScalarMulByElement(agg[k*n+start:k*n+end], &coefs[m][k])
				s.Add(s, tmp)
			}
		}
		field.ExtPool.Put(tmp)
	})

	parallel.ExecuteWithNbTasks(ratio, ratio, func(start, end int) {
		for m := start; m < end; m++ {
			smallDomain.FFTExt6(shares[m], fft.DIT, fft.WithNbTasks(tasks))
		}
	})
	return shares
}

// evalAccel, when set (by the gpu build), self-assigns the LagrangeEval
// queries of [EvalProverAction] in its place, with the same values.
var evalAccel func(les []*wiop.LagrangeEval, rt *wiop.Runtime)

// EvalProverAction self-assigns the LagrangeEval queries of every module. It
// runs in evalRound. The queries are independent, so they run concurrently,
// largest first.
type EvalProverAction struct {
	lagrangeEvals []*wiop.LagrangeEval
}

// Run self-assigns all LagrangeEval queries registered for the modules.
func (a *EvalProverAction) Run(rt *wiop.Runtime) {
	if evalAccel != nil {
		evalAccel(a.lagrangeEvals, rt)
		return
	}
	cost := make([]int, len(a.lagrangeEvals))
	for i, le := range a.lagrangeEvals {
		cost[i] = len(le.Polynomials) * le.Polynomials[0].Column.Module.RuntimeSize(rt)
	}
	parallel.ExecuteLargestFirst(cost, func(i, _ int) { a.lagrangeEvals[i].SelfAssign(rt) })
}

// ---------------------------------------------------------------------------
// Verifier action
// ---------------------------------------------------------------------------

// Verifier checks the PLONK quotient identity for one module.
// It runs in evalRound.
type Verifier struct {
	Module        *wiop.Module
	MergeCoin     *wiop.CoinField
	EvalCoin      *wiop.CoinField
	WitnessViews  []*wiop.ColumnView
	WitnessClaims []*wiop.Cell
	viewKeyToIdx  map[colViewKey]int
	// Buckets must not change after the first Check: the evaluation plan is built from them once.
	Buckets []VerifierBucket
	// Merged, when set (MergeBuckets), holds the claims of the module's
	// maxRatio shares: one identity, coin powers continuing across buckets.
	Merged []*wiop.Cell

	// planOnce guards plan, the evaluation order of the distinct expression
	// nodes of every bucket, built on the first Check.
	planOnce sync.Once
	plan     *verifierPlan
}

// Check verifies the PLONK quotient identity for the module using the runtime's claimed values.
func (gv *Verifier) Check(rt *wiop.Runtime) error {
	n := gv.Module.RuntimeSize(rt)

	if !gv.Module.IsDynamic() && n != gv.Module.Size() {
		panic(fmt.Sprintf(
			"wiop/compilers: global quotient Check called with runtime size %d but module size is %d",
			n,
			gv.Module.Size(),
		))
	}
	r := rt.GetCoinValue(gv.EvalCoin)
	coinExt := rt.GetCoinValue(gv.MergeCoin).Ext

	// Build the map from column-view key → evaluation at r.
	viewEvals := make(map[colViewKey]field.Gen, len(gv.WitnessViews))
	for i, cv := range gv.WitnessViews {
		key := colViewKey{id: cv.Column.Context.ID, shift: cv.ShiftingOffset}
		viewEvals[key] = rt.GetCellValue(gv.WitnessClaims[i])
	}

	// Compute annihilator r^n − 1.
	annihilator := computeAnnihilator(r, n)

	// Every bucket is evaluated at the same point r, so each distinct node of
	// the module -- shared between vanishings or between buckets -- is
	// evaluated once.
	gv.planOnce.Do(func() { gv.plan = newVerifierPlan(gv.Buckets) })
	vals := gv.plan.evaluate(viewEvals, r, rt)

	if gv.Merged != nil {
		return gv.checkMerged(rt, n, r, coinExt, vals, annihilator)
	}
	for b, bkt := range gv.Buckets {
		// --- Recombine quotient shares: Q(r) = Σ_k r^{kn} · Q_k(r) ---
		qr := field.ElemZero()
		rPowKN := field.ElemOne() // r^{kn}, starts at r^0 = 1
		for k, claim := range bkt.QuotientClaims {
			_ = k
			qk := rt.GetCellValue(claim) // Q_k(r)
			qr = qr.Add(rPowKN.Mul(qk))
			// Advance: r^{(k+1)n} = r^{kn} · r^n
			rPowN := computeAnnihilator(r, n) // r^n − 1 + 1 = r^n ... just compute r^n
			rPowN = rPowN.Add(field.ElemOne())
			rPowKN = rPowKN.Mul(rPowN)
		}

		// --- Compute P_agg(r) = Σ_i coin^i · P_i(r) · C_i(r) ---
		pagg := field.ElemZero()
		var coinPow field.Ext
		coinPow.SetOne()
		for i, v := range bkt.Vanishings {
			pr := vals[gv.plan.roots[b][i]]
			cr := evalCancellationAtPoint(v.CancelledPositions, n, r)
			pTimesC := pr.Mul(cr)
			// coinPow · pTimesC  (coinPow is Ext, pTimesC may be base or ext)
			var term field.Ext
			if pTimesC.IsBase() {
				pBase := pTimesC.AsBase()
				term.MulByElement(&coinPow, &pBase)
			} else {
				pExt := pTimesC.AsExt()
				term.Mul(&coinPow, &pExt)
			}
			pagg = pagg.Add(field.ElemFromExt(term))
			coinPow.Mul(&coinPow, &coinExt)
		}

		// --- Check: P_agg(r) = annihilator · Q(r) ---
		lhs := pagg
		rhs := annihilator.Mul(qr)
		diff := lhs.Sub(rhs)
		if !diff.IsZero() {
			return fmt.Errorf(
				"wiop/compilers: global quotient check failed for module (n=%d, ratio=%d): P_agg(r) ≠ (r^n−1)·Q(r)",
				n, bkt.Ratio,
			)
		}
	}
	return nil
}

// checkMerged checks Σ_b Σ_i coin^{j} P_i(r)·C_i(r) = (r^n − 1)·Σ_k r^{kn}·Q_k(r),
// j running over all the module's vanishings in bucket order.
func (gv *Verifier) checkMerged(rt *wiop.Runtime, n int, r field.Gen, coinExt field.Ext, vals []field.Gen, annihilator field.Gen) error {
	rPowN := annihilator.Add(field.ElemOne())
	qr := field.ElemZero()
	rPowKN := field.ElemOne()
	for _, claim := range gv.Merged {
		qr = qr.Add(rPowKN.Mul(rt.GetCellValue(claim)))
		rPowKN = rPowKN.Mul(rPowN)
	}
	pagg := field.ElemZero()
	var coinPow field.Ext
	coinPow.SetOne()
	for b, bkt := range gv.Buckets {
		for i, v := range bkt.Vanishings {
			pTimesC := vals[gv.plan.roots[b][i]].Mul(evalCancellationAtPoint(v.CancelledPositions, n, r))
			var term field.Ext
			if pTimesC.IsBase() {
				pBase := pTimesC.AsBase()
				term.MulByElement(&coinPow, &pBase)
			} else {
				pExt := pTimesC.AsExt()
				term.Mul(&coinPow, &pExt)
			}
			pagg = pagg.Add(field.ElemFromExt(term))
			coinPow.Mul(&coinPow, &coinExt)
		}
	}
	if !pagg.Sub(annihilator.Mul(qr)).IsZero() {
		return fmt.Errorf("wiop/compilers: merged global quotient check failed for module (n=%d)", n)
	}
	return nil
}

// computeAnnihilator computes r^n − 1.
func computeAnnihilator(r field.Gen, n int) field.Gen {
	return expFieldElem(r, n).Sub(field.ElemOne())
}

// expFieldElem computes base^exp using binary exponentiation.
func expFieldElem(base field.Gen, exp int) field.Gen {
	result := field.ElemOne()
	b := base
	for exp > 0 {
		if exp&1 == 1 {
			result = result.Mul(b)
		}
		b = b.Square()
		exp >>= 1
	}
	return result
}

// evalCancellationAtPoint evaluates C(r) = Π_{k ∈ cancelled} (r − ω_n^{norm(k)}).
func evalCancellationAtPoint(cancelled []int, n int, r field.Gen) field.Gen {
	if len(cancelled) == 0 {
		return field.ElemOne()
	}
	omega := field.RootOfUnityBy(n)
	result := field.ElemOne()
	for _, pos := range cancelled {
		k := pos
		if k < 0 {
			k = n + pos
		}
		var omegaK field.Element
		omegaK.ExpInt64(omega, int64(k))
		factor := r.Sub(field.ElemFromBase(omegaK))
		result = result.Mul(factor)
	}
	return result
}

// verifierPlan lists the distinct expression nodes (by pointer) of a
// module's vanishings in post-order, so that operands precede the nodes
// reading them, and the node of each vanishing per bucket.
type verifierPlan struct {
	nodes []verifierNode
	roots [][]int // roots[bucket][vanishing] indexes nodes
}

// verifierNode is a leaf, resolved against the claims and the runtime, or an
// operator over earlier nodes.
type verifierNode struct {
	leaf     wiop.Expression // nil for an operator node
	operator wiop.ArithmeticOperator
	operands [2]int // indices into nodes; -1 when absent
}

func newVerifierPlan(buckets []VerifierBucket) *verifierPlan {
	p := &verifierPlan{roots: make([][]int, len(buckets))}
	index := make(map[wiop.Expression]int)
	var visit func(e wiop.Expression) int
	visit = func(e wiop.Expression) int {
		if i, ok := index[e]; ok {
			return i
		}
		n := verifierNode{operands: [2]int{-1, -1}}
		if op, ok := e.(*wiop.ArithmeticOperation); ok {
			n.operator = op.Operator
			for k, o := range op.Operands {
				n.operands[k] = visit(o)
			}
		} else {
			n.leaf = e
		}
		p.nodes = append(p.nodes, n)
		index[e] = len(p.nodes) - 1
		return len(p.nodes) - 1
	}
	for b, bkt := range buckets {
		p.roots[b] = make([]int, len(bkt.Vanishings))
		for i, v := range bkt.Vanishings {
			p.roots[b][i] = visit(v.Expression)
		}
	}
	return p
}

// evaluate returns the value of every node at the point r, using the witness
// column evaluation map (from LagrangeEval claim cells). Coins and cells are
// looked up directly from the runtime.
func (p *verifierPlan) evaluate(viewEvals map[colViewKey]field.Gen, r field.Gen, rt *wiop.Runtime) []field.Gen {
	vals := make([]field.Gen, len(p.nodes))
	for i, n := range p.nodes {
		if n.leaf != nil {
			vals[i] = evalExprAtPoint(n.leaf, viewEvals, r, rt)
			continue
		}
		a0 := vals[n.operands[0]]
		switch n.operator {
		case wiop.ArithmeticOperatorAdd:
			vals[i] = a0.Add(vals[n.operands[1]])
		case wiop.ArithmeticOperatorSub:
			vals[i] = a0.Sub(vals[n.operands[1]])
		case wiop.ArithmeticOperatorMul:
			vals[i] = a0.Mul(vals[n.operands[1]])
		case wiop.ArithmeticOperatorDiv:
			vals[i] = a0.Div(vals[n.operands[1]])
		case wiop.ArithmeticOperatorDouble:
			vals[i] = a0.Add(a0)
		case wiop.ArithmeticOperatorSquare:
			vals[i] = a0.Square()
		case wiop.ArithmeticOperatorNegate:
			vals[i] = a0.Neg()
		case wiop.ArithmeticOperatorInverse:
			vals[i] = a0.Inverse()
		default:
			panic(fmt.Sprintf("wiop/compilers: unknown ArithmeticOperator %v", n.operator))
		}
	}
	return vals
}

// evalExprAtPoint evaluates a leaf expression at the point r; compound
// expressions are evaluated by [verifierPlan.evaluate].
func evalExprAtPoint(
	expr wiop.Expression,
	viewEvals map[colViewKey]field.Gen,
	r field.Gen,
	rt *wiop.Runtime,
) field.Gen {
	switch e := expr.(type) {
	case *wiop.ColumnView:
		key := colViewKey{id: e.Column.Context.ID, shift: e.ShiftingOffset}
		v, ok := viewEvals[key]
		if !ok {
			panic(fmt.Sprintf(
				"wiop/compilers: ColumnView (%v, shift=%d) not in witness eval map",
				e.Column.Context.ID, e.ShiftingOffset,
			))
		}
		return v
	case *wiop.LagrangeSelector:
		return e.EvaluateOutOfDomain(rt, r)
	case *wiop.Constant:
		return field.ElemFromBase(e.Value)
	case *wiop.CoinField:
		return rt.GetCoinValue(e)
	case *wiop.Cell:
		return rt.GetCellValue(e)
	default:
		panic(fmt.Sprintf("wiop/compilers: unsupported expression type %T in evalExprAtPoint", expr))
	}
}

// ---------------------------------------------------------------------------
// Expression tree traversal helpers
// ---------------------------------------------------------------------------

// walkLeaves calls visit on the leaves of expr in depth-first, left-to-right
// order, descending into each distinct compound node once. A leaf reachable
// only through an already-visited node was reported on the first visit, so
// the order of first occurrences is that of the full tree walk, while the cost
// is linear in the distinct nodes rather than in the tree size.
func walkLeaves(expr wiop.Expression, visit func(wiop.Expression)) {
	seen := make(map[*wiop.ArithmeticOperation]struct{})
	var walk func(wiop.Expression)
	walk = func(e wiop.Expression) {
		op, ok := e.(*wiop.ArithmeticOperation)
		if !ok {
			visit(e)
			return
		}
		if _, done := seen[op]; done {
			return
		}
		seen[op] = struct{}{}
		for _, o := range op.Operands {
			walk(o)
		}
	}
	walk(expr)
}

// collectColumnViews collects the *ColumnView leaves of expr in order of first
// occurrence. A view may appear more than once.
func collectColumnViews(expr wiop.Expression) []*wiop.ColumnView {
	var result []*wiop.ColumnView
	walkLeaves(expr, func(leaf wiop.Expression) {
		if cv, ok := leaf.(*wiop.ColumnView); ok {
			result = append(result, cv)
		}
	})
	return result
}

// collectRootColumns recursively collects all unique root *Column objects
// referenced by expr (deduplication by ObjectID).
func collectRootColumns(expr wiop.Expression) []*wiop.Column {
	views := collectColumnViews(expr)
	seen := make(map[wiop.ObjectID]*wiop.Column, len(views))
	for _, cv := range views {
		id := cv.Column.Context.ID
		if _, ok := seen[id]; !ok {
			seen[id] = cv.Column
		}
	}
	result := make([]*wiop.Column, 0, len(seen))
	for _, col := range seen {
		result = append(result, col)
	}
	return result
}

// ---------------------------------------------------------------------------
// Ratio computation
// ---------------------------------------------------------------------------

// computeRatio returns the smallest power of two ratio such that the quotient
// polynomial fits within ratio shares. The ratio is computed from the
// expression's DegreeFactor() which doesn't require knowing the module size,
// allowing compilation to proceed for dynamic-size modules.
//
// For a vanishing constraint with expression degree d = degreeFactor * (n-1)
// and c cancelled positions, the numerator polynomial has degree at most
// d + c = degreeFactor * (n-1) + c. Dividing by the annihilator (x^n - 1)
// gives a quotient of degree at most:
//
//	quotientDeg = degreeFactor * (n-1) + c - n +1
//	            = (degreeFactor - 1) * n + (c - degreeFactor + 1)
//
// For this to fit in ratio shares of size n (i.e., degree < ratio * n), we need:
//
//	ratio * n > quotientDeg
//	ratio > (degreeFactor - 1) + (c - degreeFactor +1) / n
func computeRatio(v *wiop.Vanishing) int {
	factor := v.Expression.DegreeFactor()
	// usually n > c, n >factor, so if c-factor+1> 0 ratio= factor, otherwise ratio= factor-1.
	// We use
	// max(1, ratio) since ratio must be at least 1.
	if len(v.CancelledPositions)-factor+1 > 0 {
		return utils.NextPowerOfTwo(max(1, factor))
	}
	return utils.NextPowerOfTwo(max(1, factor-1))
}
