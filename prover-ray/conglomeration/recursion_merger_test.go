package conglomeration

import (
	"fmt"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	multisethashing "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/multiset_hashing"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion/verifier/verifiertest"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursionguests/node"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/messagebus"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/wioptest"
	"github.com/stretchr/testify/require"
)

const errGoVerify = "verifying the proof in Go"

// newTestRecursionMerger returns the recursion merger over sys and a root
// over it, all compiled with the testing options.
func newTestRecursionMerger(t *testing.T, sys *wiop.System) (*RecursionMerger, *RecursionRoot) {
	t.Helper()
	opts := wioptest.TestingCompileOptions()
	merger, err := NewRecursionMerger(sys, verifiertest.NewMock, opts...)
	require.NoError(t, err)
	root, err := merger.NewRoot(opts...)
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
		children := make([]Node, RecursionLeafArity)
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
		{name: "foreign key box", children: []Node{merged, foreign}, wantErr: "carries a foreign key box"},
		// Proofs the verifier rejects in Go: a shard proof with a size for a
		// module the shard system has not, a merged node carrying another
		// node's proof, and a root, whose key box is the internal one but
		// whose proof is of the root program.
		{name: "forged shard proof", children: []Node{forgedProof}, wantErr: errGoVerify},
		{name: "merged node with another's proof", children: []Node{merged, stolen}, wantErr: errGoVerify},
		{name: "root as a child", children: []Node{merged, root}, wantErr: errGoVerify},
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
	fourth, err := merger.Merge([]Node{shardNode(sys, 3, elem(1))})
	require.NoError(t, err)
	mixed, err := merger.Merge([]Node{internal, fourth})
	require.NoError(t, err)

	cases := []struct {
		name      string
		children  []Node
		numShards uint
		wantErr   string
	}{
		{name: "balanced node", children: []Node{balanced}, numShards: 2},
		{name: "internal node", children: []Node{internal}, numShards: 3},
		{name: "internal node over internal and leaf nodes", children: []Node{mixed}, numShards: 4},
		{name: "too many nodes", children: []Node{balanced, third}, numShards: 3, wantErr: fmt.Sprintf("want 1 to %d", RecursionRootArity)},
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
			requireElemEqual(t, elem(1), messagebus.GetProducts(sys, root.Pub)[0], "the root should expose a balanced bus")
			box, err := node.KeyBoxOf(root.Pub)
			require.NoError(t, err)
			require.Equal(t, merger.internal.KeyBox(), box, "the root should expose the internal program's box")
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
	la, err := merger.Merge([]Node{seededShardNode(sys, 0, gamma, a)})
	require.NoError(t, err)
	lb, err := merger.Merge([]Node{seededShardNode(sys, 1, gamma, b)})
	require.NoError(t, err)
	both, err := merger.Merge([]Node{la, lb})
	require.NoError(t, err)
	_, err = finalizer.Finalize([]Node{both}, 2)
	require.NoError(t, err, "an internal merge should add the children's contributions before the root derives the seed")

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
// nodes, then the root over it and the last leaf node (see TestReducer_Last).
// The bus products balance only over all the shards, and γ derives from all
// the contributions.
func TestRecursionMerger_Reduce(t *testing.T) {
	sys := testSystem(true)
	merger, finalizer := newTestRecursionMerger(t, sys)
	const numShards = RecursionTreeArity*RecursionLeafArity + 1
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

	last := func(children []Node) (Node, error) { return finalizer.Finalize(children, numShards) }
	root, err := reduceWith(merger, 2, last, nodes...)
	require.NoError(t, err)
	require.NoError(t, finalizer.Verify(root), "the root proof should verify")
	coverage := make([]uint, numShards)
	for i := range coverage {
		coverage[i] = uint(i)
	}
	require.Equal(t, coverage, root.Coverage, "the root should cover every shard")
	requireElemEqual(t, elem(1), messagebus.GetProducts(sys, root.Pub)[0], "the root should expose a balanced bus")
	require.Equal(t, sum, messagebus.GetSharedRandomnessContribution(sys, root.Pub), "the contributions should add up")
	require.Equal(t, gamma, messagebus.GetSharedRandomnessSeed(sys, root.Pub), "the seed should be propagated")
	box, err := node.KeyBoxOf(root.Pub)
	require.NoError(t, err)
	require.Equal(t, merger.internal.KeyBox(), box, "the root should expose the internal program's box")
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

	cases := []struct {
		name string
		opts []compilers.Option
	}{
		{name: "zig", opts: []compilers.Option{compilers.ConfigurePCS(
			pcs.WithColumnElision(), pcs.WithOptimalMerkleCap(), pcs.WithFRINumQueries(2),
		)}},
		{name: "gnark", opts: []compilers.Option{compilers.ConfigurePCS(
			pcs.WithMerkleHash(fri.MerkleHashBNPacked), pcs.WithFRINumQueries(2),
		)}},
		{name: "gnark default", opts: GnarkRootOptions(DefaultGnarkRootRSBlowup, DefaultGnarkRootFRINumQueries)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			finalizer, err := merger.NewRoot(tc.opts...)
			require.NoError(t, err, "the root should compile with the target options")
			root, err := finalizer.Finalize([]Node{internal}, 3)
			require.NoError(t, err, "the root should finalize")
			require.NoError(t, finalizer.Verify(root), "the root proof should verify")
			require.NoError(t, finalizer.System().Verify(root.Proof, root.Pub), "the root proof should verify against System")
			requireElemEqual(t, elem(1), messagebus.GetProducts(sys, root.Pub)[0], "the root should expose a balanced bus")
			box, err := node.KeyBoxOf(root.Pub)
			require.NoError(t, err, "the root should expose a key box")
			require.Equal(t, merger.internal.KeyBox(), box, "the root should expose the internal program's box")
		})
	}
}
