package conglomeration

import (
	"testing"

	multisethashing "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/multiset_hashing"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion/verifier/verifiertest"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursionguests/node"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/messagebus"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/stretchr/testify/require"
)

const errGoVerify = "verifying the proof in Go"

// newTestRecursionMerger returns the recursion merger over sys and a Zig root
// over it, compiled with [profile.Test].
func newTestRecursionMerger(t *testing.T, sys *wiop.System) (*RecursionMerger, *RecursionRoot) {
	t.Helper()
	return newTestRecursionMergerWithArities(t, sys, profile.Test().Arities)
}

func newTestRecursionMergerWithArities(
	t *testing.T, sys *wiop.System, arities profile.Arities,
) (*RecursionMerger, *RecursionRoot) {
	t.Helper()
	prof := profile.Test()
	merger, err := NewRecursionMerger(sys, arities, verifiertest.NewMock, compilers.ConfigurePCS(prof.Node...))
	require.NoError(t, err)
	root, err := merger.NewRoot(compilers.ConfigurePCS(prof.Roots[targets.Zig]...))
	require.NoError(t, err)
	return merger, root
}

// requireMerged checks that n is a merged node over sys covering coverage,
// whose proof verifies under program (the leaf or internal program), whose
// bus product is bus and whose key box is program's: empty for the leaf
// program, the internal program's otherwise.
func requireMerged(t *testing.T, merger *RecursionMerger, program *node.Program, n Node, coverage []uint, bus field.Gen) {
	t.Helper()
	require.Equal(t, Merged, n.Kind, "a merge should yield a merged node")
	require.Equal(t, coverage, n.Coverage, "the node should cover every child")
	require.NoError(t, program.Verify(n.Proof, n.Pub), "the node proof should verify")
	requireElemEqual(t, bus, messagebus.GetProducts(merger.sys, n.Pub)[0], "the bus product should be multiplied")
	box, err := node.KeyBoxOf(n.Pub)
	require.NoError(t, err)
	want := field.Octuplet{}
	if program != merger.leaf {
		want = merger.internal.KeyBox()
	}
	require.Equal(t, want, box, "the key box should be the program's")
}

// requireStatement checks that root, a root of finalizer, exposes the
// statement only: the guest output and program VK of child, a node under it.
func requireStatement(t *testing.T, sys *wiop.System, finalizer *RecursionRoot, child, root Node) {
	t.Helper()
	rootSys := finalizer.System()
	require.Len(t, root.Pub, risc5.NumGuestPublicOutputs+risc5.NumProgramVK, "the root should expose the statement only")
	require.Equal(t, risc5.GetGuestPublicOutputs(sys, child.Pub), risc5.GetGuestPublicOutputs(rootSys, root.Pub),
		"the root should expose the guest output")
	require.Equal(t, risc5.GetProgramVK(sys, child.Pub), risc5.GetProgramVK(rootSys, root.Pub),
		"the root should expose the program VK")
}

// TestRecursionMerger_Merge checks the merges of shard proofs and merged
// nodes, and the rejections of disagreeing or malformed children and of
// children whose proof does not verify.
func TestRecursionMerger_Merge(t *testing.T) {
	sys := testSystem(false)
	merger, finalizer := newTestRecursionMerger(t, sys)

	t.Run("lifted shard", func(t *testing.T) {
		n, err := merger.Merge([]Node{shardNode(sys, 3, elem(5))})
		require.NoError(t, err)
		requireMerged(t, merger, merger.leaf, n, []uint{3}, elem(5))
	})

	t.Run("full arity, then two merged nodes", func(t *testing.T) {
		children := make([]Node, merger.Arities().Leaf)
		for i := range children {
			children[i] = shardNode(sys, uint(i), elem(2))
		}
		first, err := merger.Merge(children)
		require.NoError(t, err)
		requireMerged(t, merger, merger.leaf, first, []uint{0, 1, 2}, elem(8))
		second, err := merger.Merge([]Node{shardNode(sys, 6, elem(3)), shardNode(sys, 7, elem(5))})
		require.NoError(t, err)
		n, err := merger.Merge([]Node{first, second})
		require.NoError(t, err)
		requireMerged(t, merger, merger.internal, n, []uint{0, 1, 2, 6, 7}, elem(8*15))

		// Any depth: an internal node and a leaf node merge together.
		third, err := merger.Merge([]Node{shardNode(sys, 8, elem(7))})
		require.NoError(t, err)
		deeper, err := merger.Merge([]Node{n, third})
		require.NoError(t, err)
		requireMerged(t, merger, merger.internal, deeper, []uint{0, 1, 2, 6, 7, 8}, elem(8*15*7))
	})

	merged, err := merger.Merge([]Node{shardNode(sys, 2, elem(1))})
	require.NoError(t, err)
	foreign, err := merger.Merge([]Node{shardNode(sys, 3, elem(1))})
	require.NoError(t, err)
	foreign.Pub[len(foreign.Pub)-1] = elem(9)
	forgedVK := shardNode(sys, 1, elem(1))
	forgedVK.Pub[programVKPos+2] = elem(8)
	forgedProof := shardNode(sys, 0, elem(1))
	forgedProof.Proof.DynamicSizes = map[int]int{0: 8}
	stolen, err := merger.Merge([]Node{shardNode(sys, 5, elem(2))})
	require.NoError(t, err)
	stolen.Proof = merged.Proof
	lifted, err := merger.Merge([]Node{shardNode(sys, 0, elem(1))})
	require.NoError(t, err)
	root, err := finalizer.Finalize([]Node{lifted}, 1)
	require.NoError(t, err)
	cases := []struct {
		name     string
		children []Node
		wantErr  string
	}{
		{name: "forged VK limb", children: []Node{shardNode(sys, 0, elem(1)), forgedVK},
			wantErr: "nodes [0] and [1] have different ProgramVerificationKey_2"},
		{name: "overlapping coverage", children: []Node{shardNode(sys, 0, elem(1)), shardNode(sys, 0, elem(1))}, wantErr: "covered twice"},
		{name: "wrong length", children: []Node{{Coverage: []uint{1}, Pub: make(wiop.PublicInput, 5)}}, wantErr: "has 5 public inputs, want 41"},
		{name: "shard-sized merged node", children: []Node{merged, {Kind: Merged, Coverage: []uint{4}, Pub: shardNode(sys, 4, elem(1)).Pub}},
			wantErr: "has 41 public inputs, want 49"},
		{name: "root as a child", children: []Node{merged, root}, wantErr: "has 40 public inputs, want 49"},
		{name: "foreign key box", children: []Node{merged, foreign}, wantErr: "carries a foreign key box"},
		// Proofs the verifier rejects in Go: a shard proof with a size for a
		// module the shard system has not, and a merged node carrying another
		// node's proof.
		{name: "forged shard proof", children: []Node{forgedProof}, wantErr: errGoVerify},
		{name: "merged node with another's proof", children: []Node{merged, stolen}, wantErr: errGoVerify},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := merger.Merge(tc.children)
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// TestRecursionMerger_Finalize checks the root merge of merged nodes, leaf
// and internal ones alike: complete coverage and a balanced bus, proved by
// the root program. An unbalanced bus is named by the merger before a proof
// is attempted (the root program's own rejection is node.TestNew_Rejects).
func TestRecursionMerger_Finalize(t *testing.T) {
	sys := testSystem(false)
	merger, finalizer := newTestRecursionMerger(t, sys)
	inv := elem(7).Inverse()
	balanced, err := merger.Merge([]Node{shardNode(sys, 0, elem(7)), shardNode(sys, 1, inv)})
	require.NoError(t, err)
	unbalanced, err := merger.Merge([]Node{shardNode(sys, 0, elem(7)), shardNode(sys, 1, elem(7))})
	require.NoError(t, err)
	third, err := merger.Merge([]Node{shardNode(sys, 2, elem(1))})
	require.NoError(t, err)
	internal, err := merger.Merge([]Node{balanced, third})
	require.NoError(t, err)

	cases := []struct {
		name      string
		children  []Node
		numShards uint
		wantErr   string
	}{
		{name: "balanced node", children: []Node{balanced}, numShards: 2},
		{name: "internal node", children: []Node{internal}, numShards: 3},
		{name: "unbalanced bus", children: []Node{unbalanced}, numShards: 2, wantErr: "does not balance across the shards"},
		{name: "missing shard", children: []Node{balanced}, numShards: 3, wantErr: "missing shard 2"},
		{name: "shard proof", children: []Node{shardNode(sys, 0, elem(1))}, numShards: 1, wantErr: "want a merged node"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, err := finalizer.Finalize(tc.children, tc.numShards)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.NoError(t, finalizer.Verify(root), "the root proof should verify")
			requireStatement(t, sys, finalizer, tc.children[0], root)
		})
	}
}

// TestRecursionMerger_SharedRandomness checks that the contributions add up
// in a merge and that the root's γ must be derived from them, named by the
// merger before a proof is attempted (the root program's own rejection is
// node.TestNew_Seed).
func TestRecursionMerger_SharedRandomness(t *testing.T) {
	sys := testSystem(true)
	merger, finalizer := newTestRecursionMerger(t, sys)
	a := multisethashing.Hash(field.Octuplet{field.NewElement(1)})
	b := multisethashing.Hash(field.Octuplet{field.NewElement(2)})
	sum := multisethashing.Combine(a, b)
	gamma := multisethashing.ToSeed(sum)

	n, err := merger.Merge([]Node{seededShardNode(sys, 0, gamma, a), seededShardNode(sys, 1, gamma, b)})
	require.NoError(t, err)
	require.Equal(t, sum, messagebus.GetSharedRandomnessContribution(sys, n.Pub), "the contributions should add up")
	require.Equal(t, gamma, messagebus.GetSharedRandomnessSeed(sys, n.Pub), "the seed should be propagated")
	_, err = finalizer.Finalize([]Node{n}, 2)
	require.NoError(t, err, "a seed derived from the contributions should finalize")

	_, err = merger.Merge([]Node{seededShardNode(sys, 0, gamma, a), seededShardNode(sys, 1, field.Octuplet{}, b)})
	require.ErrorContains(t, err, "have different SharedRandomnessSeed_0")

	lifted, err := merger.Merge([]Node{seededShardNode(sys, 0, gamma, a)})
	require.NoError(t, err)
	_, err = finalizer.Finalize([]Node{lifted}, 1)
	require.ErrorContains(t, err, "not derived from the shards' contributions")
}

// TestRecursionMerger_Reduce reduces to a root, through the reducer, enough
// shards for an internal merge, merges running in the background: six full
// leaf merges and a lifted shard, an internal node over six of the leaf
// nodes, one over it and the last leaf node, then the root over that one (see
// TestReducer_Last).
// The bus products balance only over all the shards, and γ derives from all
// the contributions.
func TestRecursionMerger_Reduce(t *testing.T) {
	sys := testSystem(true)
	merger, finalizer := newTestRecursionMerger(t, sys)
	arities := merger.Arities()
	numShards := arities.Internal*arities.Leaf + 1
	contributions := make([]multisethashing.MSetHash, numShards)
	sum := multisethashing.Identity()
	for i := range contributions {
		contributions[i] = multisethashing.Hash(field.Octuplet{field.NewElement(uint64(i + 1))})
		sum = multisethashing.Combine(sum, contributions[i])
	}
	gamma := multisethashing.ToSeed(sum)
	nodes := make([]Node, numShards)
	product := elem(1)
	for i := range nodes {
		nodes[i] = seededShardNode(sys, uint(i), gamma, contributions[i])
		bus := elem(uint(i + 2))
		if i == numShards-1 {
			bus = product.Inverse()
		}
		nodes[i].Pub[busPos] = bus
		product = product.Mul(bus)
	}

	last := func(children []Node) (Node, error) { return finalizer.Finalize(children, uint(numShards)) }
	root, err := reduceWith(merger, 2, last, nodes...)
	require.NoError(t, err)
	require.NoError(t, finalizer.Verify(root), "the root proof should verify")
	coverage := make([]uint, numShards)
	for i := range coverage {
		coverage[i] = uint(i)
	}
	require.Equal(t, coverage, root.Coverage, "the root should cover every shard")
	requireStatement(t, sys, finalizer, nodes[0], root)
}

// TestRecursionMerger_RootOptions checks that roots of one merger take the
// compiler options of their own external target verifiers, which
// size-obliviousness excludes: each root finalizes and verifies the same
// internal node of the merger's tree.
func TestRecursionMerger_RootOptions(t *testing.T) {
	sys := testSystem(false)
	merger, _ := newTestRecursionMerger(t, sys)
	inv := elem(7).Inverse()
	balanced, err := merger.Merge([]Node{shardNode(sys, 0, elem(7)), shardNode(sys, 1, inv)})
	require.NoError(t, err, "the leaf merge should prove")
	third, err := merger.Merge([]Node{shardNode(sys, 2, elem(1))})
	require.NoError(t, err, "the lifted shard should prove")
	internal, err := merger.Merge([]Node{balanced, third})
	require.NoError(t, err, "the internal merge should prove")

	prof := profile.Test()
	for _, target := range []targets.Target{targets.Zig, targets.Gnark} {

		t.Run(string(target), func(t *testing.T) {
			finalizer, err := merger.NewRoot(compilers.ConfigurePCS(prof.Roots[target]...))
			require.NoError(t, err, "the root should compile with the target options")
			root, err := finalizer.Finalize([]Node{internal}, 3)
			require.NoError(t, err, "the root should finalize")
			require.NoError(t, finalizer.Verify(root), "the root proof should verify")
			require.NoError(t, finalizer.System().Verify(root.Proof, root.Pub), "the root proof should verify against System")
			requireStatement(t, sys, finalizer, internal, root)
		})
	}
}

// TestRecursionMerger_CustomArities checks that non-default arities flow from
// NewRecursionMerger through leaf, internal, and root programs, and that
// invalid arities are rejected.
func TestRecursionMerger_CustomArities(t *testing.T) {
	sys := testSystem(false)
	_, err := NewRecursionMerger(sys, profile.Arities{}, verifiertest.NewMock)
	require.ErrorContains(t, err, "invalid arities")

	arities := profile.Arities{Leaf: 2, Internal: 3, Root: 2}
	merger, finalizer := newTestRecursionMergerWithArities(t, sys, arities)
	inv := elem(5).Inverse()
	a, err := merger.Merge([]Node{shardNode(sys, 0, elem(5)), shardNode(sys, 1, elem(1))})
	require.NoError(t, err)
	b, err := merger.Merge([]Node{shardNode(sys, 2, inv)})
	require.NoError(t, err)

	// Root accepts 2 leaf nodes directly when Root == 2.
	root, err := finalizer.Finalize([]Node{a, b}, 3)
	require.NoError(t, err)
	require.NoError(t, finalizer.Verify(root))
	requireStatement(t, sys, finalizer, a, root)

	_, err = merger.Merge([]Node{shardNode(sys, 0, elem(1)), shardNode(sys, 1, elem(1)), shardNode(sys, 2, elem(1))})
	require.ErrorContains(t, err, "merging 3 nodes, want 1 to 2")
}
