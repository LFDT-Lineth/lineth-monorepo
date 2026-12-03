package conglomeration

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/stretchr/testify/require"
)

// TestTree builds a tree on the in-machine verifier, at two FRI queries, over
// a stand-in shard system with the RISCV-ZKC statement: a shard proof is
// merged and finalized into a root proof of that statement, and the Zig
// verifier of the root is generated.
func TestTree(t *testing.T) {
	queries := pcs.WithFRINumQueries(2)
	p := Profile{
		Shard: []compilers.Option{compilers.ConfigurePCS(pcs.WithSizeOblivious(), queries)},
		Node:  []compilers.Option{compilers.ConfigurePCS(queries)},
		Roots: map[Target][]compilers.Option{
			TargetZig: {compilers.ConfigurePCS(pcs.WithColumnElision(), pcs.WithOptimalMerkleCap(), queries)},
		},
	}
	sys, err := devmode.NewSystem(p.Shard...)
	require.NoError(t, err, "the stand-in shard system")
	tree, err := NewTree(sys, p, TargetZig)
	require.NoError(t, err, "the tree should compile")

	statement := make(wiop.PublicInput, devmode.NumPublicInputs)
	for i := range statement {
		statement[i] = field.ElemFromBase(field.NewElement(uint64(i + 1)))
	}
	proof, pub, err := devmode.Prove(sys, statement)
	require.NoError(t, err, "the shard proof")
	leaf, err := tree.Merger.Merge([]Node{{Coverage: []uint{0}, Proof: proof, Pub: pub}})
	require.NoError(t, err, "the leaf merge")
	root, err := tree.Roots[TargetZig].Finalize([]Node{leaf}, 1)
	require.NoError(t, err, "the root merge")
	require.NoError(t, tree.Roots[TargetZig].Verify(root), "the root proof should verify")
	require.Equal(t, statement, root.Pub, "the root should prove the shard's statement")

	path := filepath.Join(t.TempDir(), "root.zig")
	require.NoError(t, tree.WriteZigVerifier(path, "test"), "verifier-ray should support the root system")
	src, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(src), "system_0_spec", "the source should declare the root system")

	_, err = tree.LoadGnarkWrapper(t.TempDir())
	require.ErrorContains(t, err, "no root for the gnark verifier")
	_, err = NewTree(sys, p, TargetGnark)
	require.ErrorContains(t, err, "no root for the gnark verifier", "a target needs its options in the profile")
}
