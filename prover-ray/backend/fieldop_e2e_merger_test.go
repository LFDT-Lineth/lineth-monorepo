package backend

import (
	"slices"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/conglomeration"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursionguests/node"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/wioptest"
	"github.com/stretchr/testify/require"
)

// TestE2ENodeMerger runs the merger of TestFieldOp_EndToEnd on real proofs of
// a small shard program, as node.TestRealVerifier does: two leaves over three
// shards, an internal node over a leaf, an internal node over that internal
// node and the other leaf, then the root, whose public inputs combine the
// shards'. It checks the records of each merge, and that a root that does not
// cover every shard is rejected.
func TestE2ENodeMerger(t *testing.T) {
	if testing.Short() {
		t.Skip("proves a conglomeration tree with the real verifier")
	}
	opts := wioptest.TestingCompileOptions()
	// 2 output bytes, 1 VK limb, 1 bus product
	l := node.Layout{
		{Tag: "Out", Index: 0, Op: node.OpEqual}, {Tag: "Out", Index: 1, Op: node.OpEqual},
		{Tag: "VK", Index: 0, Op: node.OpEqual},
		{Tag: "Bus", Index: 0, Ext: true, Op: node.OpMul},
	}
	shard := newE2EShardProgram(t, l, opts)
	m, err := newE2ENodeMerger(shard.Sys, l, opts, opts, func(_ string, step func() error) error { return step() })
	require.NoError(t, err, "the programs should compile on the real verifier")
	progs := m.programs()
	require.Len(t, progs, 3)
	for i, kind := range []string{"leaf", "internal", "root"} {
		p := progs[i]
		require.Equal(t, kind, p.Kind)
		require.Positive(t, p.Columns, "%s columns", kind)
		require.GreaterOrEqual(t, p.Width, p.Columns, "%s width", kind)
		require.Positive(t, p.Cells, "%s cells: static modules", kind)
		require.NotEmpty(t, p.Chip, "%s largest chip", kind)
		require.Positive(t, p.ChipRows, "%s largest chip", kind)
		require.LessOrEqual(t, p.ChipRows, wiop.ColumnSizeMaxSupported, "%s largest chip", kind)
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
	shards := make([]conglomeration.Node, 3)
	for i, b := range []field.Ext{bus, inv, one} {
		shards[i] = conglomeration.Node{Coverage: []uint{uint(i)}}
		shards[i].Proof, shards[i].Pub = shard.prove(t, l, b)
	}

	leafA, err := m.Merge(shards[:2])
	require.NoError(t, err, "a leaf over two shards")
	leafB, err := m.Merge(shards[2:])
	require.NoError(t, err, "a leaf over one shard")
	int1, err := m.Merge([]conglomeration.Node{leafA})
	require.NoError(t, err, "an internal node over a leaf")
	int2, err := m.Merge([]conglomeration.Node{int1, leafB})
	require.NoError(t, err, "an internal node over an internal node and a leaf")
	require.Equal(t, []uint{0, 1, 2}, int2.Coverage)

	_, err = m.Finalize([]conglomeration.Node{int1}, 3)
	require.ErrorContains(t, err, "the root covers 2 of 3 shards")
	root, err := m.Finalize([]conglomeration.Node{int2}, 3)
	require.NoError(t, err, "the root over the internal node")
	require.NoError(t, m.root.Verify(root.Proof, root.Pub), "the root proof should verify")
	require.Equal(t, shards[0].Pub[:3], root.Pub[:3], "the root should propagate the output and VK")
	product := root.Pub[3].AsExt()
	require.True(t, product.IsOne(), "the root should multiply the bus products to one")
	box, err := node.KeyBoxOf(root.Pub)
	require.NoError(t, err)
	require.Equal(t, m.internal.KeyBox(), box, "the root should publish the internal program's key box")

	recs := m.records()
	kinds := make([]string, len(recs))
	leaves := make([]int, len(recs))
	for i, r := range recs {
		kinds[i], leaves[i] = r.Kind, r.LeafChildren
		require.Positive(t, r.ProveSec, "merge %d should time its proof", i)
	}
	require.Equal(t, []string{"leaf", "leaf", "internal", "internal", "root"}, kinds)
	require.Equal(t, []int{0, 0, 1, 1, 0}, leaves, "the leaf children of each merge")
}

// e2eShardProgram is a machine program publishing its inputs as public inputs
// of a layout: a shard system with real shard proofs, as in
// recursionguests/node's tests.
type e2eShardProgram struct{ *recursion.Program }

func newE2EShardProgram(t *testing.T, l node.Layout, opts []compilers.Option) e2eShardProgram {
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
	p, err := m.Compile(append(slices.Clone(opts), compilers.ConfigurePCS(pcs.WithSizeOblivious()))...)
	require.NoError(t, err, "the shard program should compile")
	return e2eShardProgram{p}
}

// prove returns a shard proof whose bus product is bus, its other public
// inputs fixed.
func (s e2eShardProgram) prove(t *testing.T, l node.Layout, bus field.Ext) (wiop.Proof, wiop.PublicInput) {
	t.Helper()
	in := make([]recursion.Cell, len(l))
	for pos, role := range l {
		if role.Ext {
			in[pos] = recursion.E6Cell(bus)
		} else {
			in[pos] = recursion.ScalarCell(field.NewElement(uint64(100 + pos)))
		}
	}
	run, err := s.Execute(in)
	require.NoError(t, err)
	proof, pub := s.Prove(run)
	require.NoError(t, s.Verify(proof, pub), "the shard proof should verify natively")
	return proof, pub
}
