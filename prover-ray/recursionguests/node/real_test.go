package node_test

import (
	"slices"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion/verifier"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursionguests/node"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/stretchr/testify/require"
)

// shardProgram is a machine program publishing its inputs as the public
// inputs of the layout l: the shard system of the tests with the real
// verifier, whose shard proofs are real proofs.
type shardProgram struct {
	*recursion.Program
	l node.Layout
}

func newShardProgram(t *testing.T, l node.Layout) shardProgram {
	t.Helper()
	m := &recursion.Machine{}
	for _, role := range l {
		kind, in := recursion.KindScalar, 0
		if role.Ext {
			kind, in = recursion.KindE6, m.InputE6()
		} else {
			in = m.InputScalar()
		}
		m.Public(in, kind, role.Tag, role.Index)
	}
	p, err := m.Compile(append(slices.Clone(testOpts), compilers.ConfigurePCS(pcs.WithSizeOblivious()))...)
	require.NoError(t, err, "the shard program should compile")
	return shardProgram{p, l}
}

// prove returns a shard proof of the public inputs pub.
func (s shardProgram) prove(t *testing.T, pub wiop.PublicInput) node.Child {
	t.Helper()
	in := make([]recursion.Cell, len(pub))
	for pos, v := range pub {
		if s.l[pos].Ext {
			in[pos] = recursion.E6Cell(v.AsExt())
		} else {
			in[pos] = recursion.ScalarCell(v.AsBase())
		}
	}
	run, err := s.Execute(in)
	require.NoError(t, err)
	proof, got := s.Prove(run)
	require.NoError(t, s.Verify(proof, got), "the shard proof should verify natively")
	requirePubEqual(t, pub, got, "the shard proof's public inputs")
	return node.Child{Proof: proof, Pub: got}
}

// TestRealVerifier runs a conglomeration tree on real proofs, with the
// in-machine wiop verifier: two leaves over three shards, an internal node
// over a leaf, an internal node over that internal node (a proof of its own
// program, verified under the key and heights of its key box) and the other
// leaf, then the root, whose proof verifies natively. A node child claimed
// under another height fails.
func TestRealVerifier(t *testing.T) {
	if testing.Short() {
		t.Skip("proves a conglomeration tree with the real verifier")
	}
	l := testLayout(1, false)
	shard := newShardProgram(t, l)
	arities := profile.Test().Arities
	start := time.Now()
	leafP, err := node.NewLeaf(arities.Leaf, l, shard.Sys, verifier.New, testOpts...)
	require.NoError(t, err, "the leaf program should build on the real verifier")
	internal, err := node.NewInternal(arities.Internal, l, leafP, verifier.New, testOpts...)
	require.NoError(t, err, "the internal program should build on the real verifier")
	root, err := node.NewRoot(arities.Root, l, leafP, internal, verifier.New, testOpts...)
	require.NoError(t, err, "the root program should build on the real verifier")

	t.Logf("programs built in %v", time.Since(start))
	for _, p := range []*node.Program{leafP, internal, root} {
		heights := make([]int, len(p.Sys.Modules))
		for k, mod := range p.Sys.Modules {
			heights[k] = mod.Size()
		}
		t.Logf("program %d: chip heights %v", p.Kind, heights)
	}

	// three shards whose bus products multiply to one
	var c recursion.Cell
	for i := range recursion.KindE6 {
		c[i] = field.NewElement(uint64(3 + i))
	}
	bus := recursion.CellE6(c)
	var inv, one field.Ext
	inv.Inverse(&bus)
	one.SetOne()
	pub := func(b field.Ext) wiop.PublicInput {
		p := make(wiop.PublicInput, len(l))
		for pos, role := range l {
			if role.Ext {
				p[pos] = field.ElemFromExt(b)
			} else {
				p[pos] = field.ElemFromBase(field.NewElement(uint64(100 + pos)))
			}
		}
		return p
	}
	shards := []node.Child{shard.prove(t, pub(bus)), shard.prove(t, pub(inv)), shard.prove(t, pub(one))}

	start = time.Now()
	proof, p, err := leafP.ProveChildren(field.Octuplet{}, shards[:2]...)
	require.NoError(t, err, "a leaf over two shards")
	leafA := node.Child{Proof: proof, Pub: p, Leaf: true}
	proof, p, err = leafP.ProveChildren(field.Octuplet{}, shards[2])
	require.NoError(t, err, "a leaf over one shard")
	leafB := node.Child{Proof: proof, Pub: p, Leaf: true}
	t.Logf("leaves proven in %v", time.Since(start))

	key := internal.Key()
	start = time.Now()
	proof, p, err = internal.ProveChildren(key, leafA)
	require.NoError(t, err, "an internal node over a leaf")
	int1 := node.Child{Proof: proof, Pub: p}
	proof, p, err = internal.ProveChildren(key, int1, leafB)
	require.NoError(t, err, "an internal node over an internal node and a leaf")
	int2 := node.Child{Proof: proof, Pub: p}
	t.Logf("internal nodes proven in %v", time.Since(start))

	start = time.Now()
	_, p, err = root.ProveChildren(key, int2)
	require.NoError(t, err, "the root over the internal node")
	t.Logf("root proven in %v", time.Since(start))
	requirePubEqual(t, want(l, internal.KeyBox(), pubs(shards)...)[:len(l.Statement())], p,
		"the root should expose the statement of the three shards")

	// the internal node's first height input, after the key, changed: its
	// node child does not verify under it
	cells, err := internal.Inputs(key, int1)
	require.NoError(t, err)
	cells[1][0].Add(&cells[1][0], new(field.Element).SetOne())
	if run, err := internal.Execute(cells); err == nil {
		proof, p := internal.Prove(run)
		require.Error(t, internal.Verify(proof, p), "a node child should not verify under another height")
	}
}
