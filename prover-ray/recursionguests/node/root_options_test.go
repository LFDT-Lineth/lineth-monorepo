package node_test

import (
	"math/rand/v2"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion/verifier/verifiertest"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursionguests/node"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/stretchr/testify/require"
)

// zigRootOpts and gnarkRootOpts are root compiler options in the shape of the
// external target verifiers': column elision and a Merkle cap for the Zig
// verifier, the BLSPacked Merkle hash for a gnark BLS12-381 verifier. Both exclude
// size-obliviousness.
var (
	zigRootOpts = []compilers.Option{compilers.ConfigurePCS(
		pcs.WithColumnElision(), pcs.WithOptimalMerkleCap(), pcs.WithFRINumQueries(2),
	)}
	gnarkRootOpts = []compilers.Option{compilers.ConfigurePCS(
		pcs.WithMerkleHash(fri.MerkleHashBLSPacked), pcs.WithFRINumQueries(2),
	)}
)

// TestNewRoot_TargetOptions checks that the root program compiles with the
// options of an external target verifier, which size-obliviousness excludes,
// over size-oblivious leaf and internal programs, and that it proves and
// verifies a balanced root over a leaf node.
func TestNewRoot_TargetOptions(t *testing.T) {
	cases := []struct {
		name string
		opts []compilers.Option
	}{
		{name: "zig", opts: zigRootOpts},
		{name: "gnark", opts: gnarkRootOpts},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := rand.New(rand.NewPCG(11, 12))
			l := testLayout(1, false)
			leaf, err := node.NewLeaf(l, stubSystem(l, shardKey), verifiertest.NewMock, testOpts...)
			require.NoError(t, err, "the leaf program should compile")
			internal, err := node.NewInternal(l, leaf, verifiertest.NewMock, testOpts...)
			require.NoError(t, err, "the internal program should compile")
			root, err := node.NewRoot(l, leaf, internal, verifiertest.NewMock, tc.opts...)
			require.NoError(t, err, "the root program should compile with the target options")

			// Two shards whose bus products cancel, merged into a leaf node.
			a, b := shards(r, l, 2)[0], shards(r, l, 1)[0]
			bus := a.Pub[6].AsExt()
			var inv field.Ext
			inv.Inverse(&bus)
			b.Pub[6] = field.ElemFromExt(inv)
			proof, leafPub, err := leaf.ProveChildren(field.Octuplet{}, a, b)
			require.NoError(t, err, "the leaf node should prove")

			proof, pub, err := root.ProveChildren(internal.Key(), node.Child{Proof: proof, Pub: leafPub, Leaf: true})
			require.NoError(t, err, "the root should prove")
			require.NoError(t, root.Verify(proof, pub), "the root proof should verify")
			requirePubEqual(t, leafPub[:len(l.Statement())], pub, "the root should expose the statement only")
		})
	}
}

// TestNew_RejectsIncompatibleOptions checks that the leaf and internal
// programs stay size-oblivious, rejecting the options it excludes, and that
// the root, which is not, still rejects an incompatible combination.
func TestNew_RejectsIncompatibleOptions(t *testing.T) {
	l := testLayout(1, false)
	tr := newTree(t, l)
	sys := stubSystem(l, shardKey)
	elision := compilers.ConfigurePCS(pcs.WithColumnElision())
	capped := compilers.ConfigurePCS(pcs.WithOptimalMerkleCap())
	const conflictElision = "WithModuleGroups conflicts with WithColumnElision"
	const conflictCap = "WithModuleGroups conflicts with Merkle cap"

	cases := []struct {
		name, wantErr string
		build         func() error
	}{
		{name: "leaf with column elision", wantErr: conflictElision, build: func() error {
			_, err := node.NewLeaf(l, sys, verifiertest.NewMock, elision)
			return err
		}},
		{name: "internal with column elision", wantErr: conflictElision, build: func() error {
			_, err := node.NewInternal(l, tr.leaf, verifiertest.NewMock, elision)
			return err
		}},
		{name: "internal with a Merkle cap", wantErr: conflictCap, build: func() error {
			_, err := node.NewInternal(l, tr.leaf, verifiertest.NewMock, capped)
			return err
		}},
		{name: "root size-oblivious with column elision", wantErr: conflictElision, build: func() error {
			_, err := node.NewRoot(l, tr.leaf, tr.internal, verifiertest.NewMock,
				compilers.ConfigurePCS(pcs.WithSizeOblivious(), pcs.WithColumnElision()))
			return err
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.ErrorContains(t, tc.build(), tc.wantErr, "the options should be rejected")
		})
	}
}
