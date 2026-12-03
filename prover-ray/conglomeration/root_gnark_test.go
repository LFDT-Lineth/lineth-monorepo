package conglomeration

import (
	"bytes"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion/verifier"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursionguests/node"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/global"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/messagebus"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/scs"
	"github.com/consensys/gnark/test"
	"github.com/stretchr/testify/require"
)

// PROTOTYPE: the size of the gnark wrapper circuit of the conglomeration
// root, built on the real in-machine verifier.
//
// The wrapper (wiop.WrapperCircuit, PLONK over BN254) verifies the root's
// proof. PLONK over BN254 has no domain above 2^28, so the circuit must stay
// below 2^28 constraints. Its size is that of the root's wiop verifier: a
// part that does not depend on the root's FRI queries, and a part per query.
// The tests measure both for several FRI profiles of the root, and give the
// size at the query count each blowup needs for the same security
// (wioptest.RSBlowupBenchConfigs).
//
// They are slow and need memory: set ROOT_GNARK=1 to run them.

// gnarkLimit is the largest PLONK domain over BN254, and gnarkTarget the
// size to stay under: 90% of it.
const (
	gnarkLimit  = 1 << 28
	gnarkTarget = gnarkLimit / 10 * 9
)

func skipUnlessRootGnark(t *testing.T) {
	t.Helper()
	if os.Getenv("ROOT_GNARK") == "" {
		t.Skip("set ROOT_GNARK=1 to measure the gnark wrapper circuit of the root")
	}
}

// r5ShardSystem is the RISCV-ZKC shard system, compiled size-oblivious at
// the production query count and without shared randomness, as the backend
// compiles it today.
func r5ShardSystem(t *testing.T) *wiop.System {
	t.Helper()
	binF, err := embedded.CompiledBinaryFile()
	require.NoError(t, err, "the R5 arithmetization")
	bin, err := binF.MarshalBinary()
	require.NoError(t, err)
	sys := wiop.NewSystemf("shard")
	sys.NewRound()
	zkcdriver.NewZkCDriver(sys, zkcdriver.Settings{TraceRound: 1, ShardSize: 1 << 20}, bytes.NewReader(bin))
	risc5.RegisterPublicInputs(sys)
	require.NoError(t, compilers.CompileFull(sys,
		compilers.ConfigurePCS(pcs.WithSizeOblivious()),
		compilers.ConfigureMessageBus(messagebus.WithoutSharedRandomness()),
	), "the shard system should compile")
	risc5.CheckPublicInputs(sys)
	return sys
}

// gnarkTree is the leaf and internal programs over a shard system, on the
// real in-machine verifier: what a root is built over.
type gnarkTree struct {
	shard          node.Layout
	leaf, internal *node.Program
}

func newGnarkTree(t *testing.T, sys *wiop.System, opts ...compilers.Option) gnarkTree {
	t.Helper()
	shard, err := node.LayoutOf(sys, roles)
	require.NoError(t, err, "the shard layout")
	start := time.Now()
	leaf, err := node.NewLeaf(shard, sys, verifier.New, opts...)
	require.NoError(t, err, "the leaf program")
	internal, err := node.NewInternal(shard, leaf, verifier.New, opts...)
	require.NoError(t, err, "the internal program")
	t.Logf("leaf and internal programs compiled in %v", time.Since(start).Round(time.Second))
	return gnarkTree{shard, leaf, internal}
}

// rootOpts are the options of a root whose proof the gnark wrapper verifies:
// the BN-packed Merkle hash, a blowup, a query count and a Merkle cap height.
func rootOpts(blowup, queries, capHeight int) []compilers.Option {
	opts := []pcs.Option{
		pcs.WithMerkleHash(fri.MerkleHashBNPacked), pcs.WithRSBlowup(blowup), pcs.WithFRINumQueries(queries),
	}
	if capHeight > 0 {
		opts = append(opts, pcs.WithMerkleCapHeight(capHeight))
	}
	return []compilers.Option{compilers.ConfigurePCS(opts...)}
}

// root compiles the root program of the tree with the options of rootOpts.
func (tr gnarkTree) root(blowup, queries, capHeight int) (*node.Program, error) {
	return node.NewRoot(tr.shard, tr.leaf, tr.internal, verifier.New, rootOpts(blowup, queries, capHeight)...)
}

// tallest returns the log of the largest module of a program.
func tallest(p *node.Program) int {
	res := 0
	for _, lg := range verifier.LogHeights(p.Sys) {
		res = max(res, lg)
	}
	return res
}

// wrapperConstraints compiles the gnark wrapper circuit of a root system and
// returns its number of constraints.
func wrapperConstraints(t *testing.T, sys *wiop.System) int {
	t.Helper()
	start := time.Now()
	circuit := wiop.AllocateWrapperCircuit(sys, risc5.GuestPublicOutputsPI, risc5.ProgramVKPI)
	ccs, err := frontend.Compile(ecc.BN254.ScalarField(), scs.NewBuilder, circuit)
	require.NoError(t, err, "the wrapper circuit should compile")
	n := ccs.GetNbConstraints()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	t.Logf("wrapper circuit: %d constraints, compiled in %v, %d MiB from the OS",
		n, time.Since(start).Round(time.Second), mem.Sys>>20)
	return n
}

// release frees what the previous circuit held before the next one is built.
func release() {
	runtime.GC()
	debug.FreeOSMemory()
}

// measure returns the wrapper circuit's constraints at 1 and 2 root queries
// for a blowup and cap height: the part per query is their difference.
func (tr gnarkTree) measure(t *testing.T, blowup, capHeight int) (fixed, perQuery int) {
	t.Helper()
	var counts [2]int
	for q := range counts {
		root, err := tr.root(blowup, q+1, capHeight)
		require.NoError(t, err, "the root at blowup %d should compile", blowup)
		if q == 0 {
			t.Logf("root: tallest chip 2^%d", tallest(root))
		}
		counts[q] = wrapperConstraints(t, root.Sys)
		root = nil
		release()
	}
	perQuery = counts[1] - counts[0]
	return counts[0] - perQuery, perQuery
}

// report logs the size of the wrapper circuit at the target query count.
func report(t *testing.T, blowup, queries, capHeight, fixed, perQuery int) {
	t.Helper()
	total := fixed + queries*perQuery
	verdict := "over the 2^28 limit"
	switch {
	case total <= gnarkTarget:
		verdict = "fits, under 90% of 2^28"
	case total <= gnarkLimit:
		verdict = "under 2^28, with less than 10% of margin"
	}
	t.Logf("RESULT blowup=%d queries=%d cap=%d: fixed=%d perQuery=%d total=%d (%.0f%% of 2^28): %s",
		blowup, queries, capHeight, fixed, perQuery, total, 100*float64(total)/gnarkLimit, verdict)
}

// queriesAt returns the query count paired with a blowup for the production
// security level (wioptest.RSBlowupBenchConfigs).
func queriesAt(blowup int) int {
	return map[int]int{2: 229, 4: 115, 8: 77, 16: 58}[blowup]
}

// sweep measures the wrapper circuit of the tree's root at each blowup,
// without a Merkle cap and with the cap of the target query count.
func (tr gnarkTree) sweep(t *testing.T, blowups ...int) {
	for _, blowup := range blowups {
		queries := queriesAt(blowup)
		for _, capHeight := range []int{0, int(fri.OptimalMerkleCapHeight(uint(queries)))} {
			t.Run(fmt.Sprintf("blowup=%d/cap=%d", blowup, capHeight), func(t *testing.T) {
				fixed, perQuery := tr.measure(t, blowup, capHeight)
				report(t, blowup, queries, capHeight, fixed, perQuery)
			})
		}
	}
}

// TestRootGnark_Constraints measures the wrapper circuit of the production
// root (children at blowup 2, 229 queries) for the blowups its height allows.
// The run pattern selects a profile, as blowup=8/cap=0.
func TestRootGnark_Constraints(t *testing.T) {
	skipUnlessRootGnark(t)
	tr := newGnarkTree(t, r5ShardSystem(t))
	tr.sweep(t, 2, 4, 8)

	t.Run("blowup=16", func(t *testing.T) {
		// The compiler panics: the root's tallest chip leaves no room for a
		// blowup of 16.
		defer func() {
			r := recover()
			require.NotNil(t, r, "the root should not compile at a blowup of 16")
			t.Logf("RESULT blowup=16: not possible for this root: %v", r)
		}()
		_, _ = tr.root(16, 1, 0)
	})
}

// TestRootGnark_Linear checks the model of the sweep on the root of a small
// tree: the circuit at 4 queries has the size the circuits at 1 and 2 queries
// predict.
func TestRootGnark_Linear(t *testing.T) {
	skipUnlessRootGnark(t)
	_, tr := smallGnarkTree(t)
	fixed, perQuery := tr.measure(t, 8, 0)
	root, err := tr.root(8, 4, 0)
	require.NoError(t, err)
	got := wrapperConstraints(t, root.Sys)
	want := fixed + 4*perQuery
	t.Logf("RESULT 4 queries: predicted %d, measured %d (%+.3f%%)", want, got, 100*float64(got-want)/float64(want))
	require.InEpsilon(t, want, got, 0.01, "the circuit should grow linearly with the queries")
}

// TestRootGnark_SmallRoot measures the wrapper circuit of a root half as
// tall, which a blowup of 16 fits: its children are compiled at blowup 4 and
// 115 queries, and a root's rows follow its children's query count.
func TestRootGnark_SmallRoot(t *testing.T) {
	skipUnlessRootGnark(t)
	tr := newGnarkTree(t, r5ShardSystem(t), compilers.ConfigurePCS(pcs.WithRSBlowup(4), pcs.WithFRINumQueries(115)))
	tr.sweep(t, 8, 16)
}

// smallGnarkTree is a tree at test parameters over a stand-in shard system
// with the RISCV-ZKC public inputs: its root has the chips, and so the
// constraints, of the production root, at small heights.
func smallGnarkTree(t *testing.T) (*wiop.System, gnarkTree) {
	t.Helper()
	sys, err := devmode.NewSystem(compilers.ConfigurePCS(pcs.WithSizeOblivious(), pcs.WithFRINumQueries(2)))
	require.NoError(t, err, "the stand-in shard system")
	return sys, newGnarkTree(t, sys, compilers.ConfigurePCS(pcs.WithFRINumQueries(2)))
}

// TestRootGnark_Breakdown splits the wrapper circuit of a root, at one
// query, into its parts: the circuit is counted again with one kind of
// verifier action removed from the root's system, and the difference is that
// action's cost. What is left without both is the transcript of the rounds
// and the small actions. It uses the root of a small tree.
func TestRootGnark_Breakdown(t *testing.T) {
	skipUnlessRootGnark(t)
	_, tr := smallGnarkTree(t)
	// count returns the circuit's size without the actions drop removes.
	count := func(drop func(wiop.VerifierAction) bool) int {
		root, err := tr.root(8, 1, 0)
		require.NoError(t, err)
		for _, r := range root.Sys.Rounds {
			r.VerifierActions = slices.DeleteFunc(r.VerifierActions, drop)
		}
		defer release()
		return wrapperConstraints(t, root.Sys)
	}
	isGlobal := func(a wiop.VerifierAction) bool { _, ok := a.(*global.Verifier); return ok }
	isPCS := func(a wiop.VerifierAction) bool { _, ok := a.(*pcs.OpeningVerifierAction); return ok }

	all := count(func(wiop.VerifierAction) bool { return false })
	noGlobal := count(isGlobal)
	noPCS := count(isPCS)
	rest := count(func(a wiop.VerifierAction) bool { return isGlobal(a) || isPCS(a) })
	t.Logf("RESULT breakdown at 1 query, of %d constraints: the chips' constraints %d (%.0f%%), "+
		"the PCS opening %d (%.0f%%), the transcript of the rounds and the other actions %d (%.0f%%)",
		all, all-noGlobal, 100*float64(all-noGlobal)/float64(all),
		all-noPCS, 100*float64(all-noPCS)/float64(all), rest, 100*float64(rest)/float64(all))
}

// TestRootGnark_Solves checks that the wrapper circuit accepts a root proof
// made on the real in-machine verifier, at test parameters: a stand-in shard
// system with the RISCV-ZKC public inputs, a leaf node over one shard proof,
// and the root over it, compiled as the wrapper needs.
func TestRootGnark_Solves(t *testing.T) {
	skipUnlessRootGnark(t)
	sys, tr := smallGnarkTree(t)
	root, err := tr.root(8, 1, 1)
	require.NoError(t, err, "the root program")

	pub := make(wiop.PublicInput, devmode.NumPublicInputs)
	for i := range pub {
		pub[i] = field.ElemFromBase(field.NewElement(uint64(i + 1)))
	}
	shardProof, shardPub, err := devmode.Prove(sys, pub)
	require.NoError(t, err, "the shard proof")
	leafProof, leafPub, err := tr.leaf.ProveChildren(field.Octuplet{}, node.Child{Proof: shardProof, Pub: shardPub})
	require.NoError(t, err, "the leaf node")
	rootProof, rootPub, err := root.ProveChildren(tr.internal.Key(), node.Child{Proof: leafProof, Pub: leafPub, Leaf: true})
	require.NoError(t, err, "the root")

	alloc := func() *wiop.WrapperCircuit {
		return wiop.AllocateWrapperCircuit(root.Sys, risc5.GuestPublicOutputsPI, risc5.ProgramVKPI)
	}
	start := time.Now()
	require.NoError(t, test.IsSolved(alloc(), alloc().AssignWrapperCircuit(rootProof, rootPub), ecc.BN254.ScalarField()),
		"the wrapper circuit should accept the root proof")
	t.Logf("RESULT the wrapper circuit accepts a root proof of the real verifier (solved in %v)", time.Since(start).Round(time.Second))

}
