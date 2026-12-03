//go:build gpu

package gpu

import (
	"math/rand/v2"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/poseidon2"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	gposeidon2 "github.com/consensys/gnark-crypto/field/koalabear/poseidon2"
	"github.com/stretchr/testify/require"
)

// TestPermute checks the device permutation against gnark-crypto's on 10^6
// random states.
func TestPermute(t *testing.T) {
	const count = 1_000_000
	rng := rand.New(rand.NewPCG(1, 2))
	states := make([]field.Element, 16*count)
	for i := range states {
		states[i] = field.PseudoRand(rng)
	}
	want := make([]field.Element, len(states))
	copy(want, states)
	perm := gposeidon2.NewPermutation(16, 6, 21)
	for i := range count {
		require.NoError(t, perm.Permutation(want[16*i:16*i+16]))
	}
	d, err := Permute(states)
	require.NoError(t, err)
	t.Logf("%s: %d permutations in %v (%.0f M/s)", DeviceName(), count, d, count/d.Seconds()/1e6)
	for i := range states {
		if states[i] != want[i] {
			t.Fatalf("state %d limb %d: got %v want %v", i/16, i%16, states[i].String(), want[i].String())
		}
	}
}

func TestCompress(t *testing.T) {
	const count = 100_000
	rng := rand.New(rand.NewPCG(3, 4))
	left := make([]field.Octuplet, count)
	right := make([]field.Octuplet, count)
	for i := range left {
		for k := range 8 {
			left[i][k] = field.PseudoRand(rng)
			right[i][k] = field.PseudoRand(rng)
		}
	}
	want := make([]field.Octuplet, count)
	for i := range want {
		want[i] = poseidon2.Compress(left[i], right[i])
	}
	require.NoError(t, CompressPairs(left, right))
	require.Equal(t, want, left)
}

// shapeSpec gives, per size 2^i, the base and ext widths and the groups
// (nil: ungrouped size).
type shapeSpec struct {
	base, ext int
	groups    []fri.GroupShape
}

func randomTable(rng *rand.Rand, spec []shapeSpec) fri.MultiSizeTable {
	table := make(fri.MultiSizeTable, len(spec))
	for i, s := range spec {
		n := 1 << i
		for range s.base {
			col := make([]field.Element, n)
			for r := range col {
				col[r] = field.PseudoRand(rng)
			}
			table[i].Base = append(table[i].Base, col)
		}
		for range s.ext {
			col := make([]field.Ext, n)
			for r := range col {
				col[r] = field.PseudoRandExt(rng)
			}
			table[i].Ext = append(table[i].Ext, col)
		}
		table[i].Groups = s.groups
	}
	return table
}

func encodersFor(table fri.MultiSizeTable) []*fri.RSEncoder {
	enc := make([]*fri.RSEncoder, len(table))
	for i := range table {
		e := fri.NewEncoder(uint64(2<<i), 1<<i)
		enc[i] = &e
	}
	return enc
}

// checkCommit commits table on the CPU and on the device and requires the
// same codewords, tree nodes and root.
func checkCommit(t *testing.T, table fri.MultiSizeTable) {
	t.Helper()
	want := fri.Commit(encodersFor(table), table)
	var ws Workspace
	defer ws.Free()
	for _, opt := range []Options{{CopyBack: true}, {Pinned: true, CopyBack: true}, {Pinned: true, Phased: true, CopyBack: true}} {
		root, _, err := ws.Commit(table, opt)
		require.NoError(t, err)
		enc, nodes := ws.Host(table)
		for i := range table {
			for k := range table[i].Base {
				require.Equal(t, want.EncodedTable[i].Base[k], enc[i].Base[k], "size %d base column %d (%+v)", i, k, opt)
			}
			for k := range table[i].Ext {
				require.Equal(t, want.EncodedTable[i].Ext[k], enc[i].Ext[k], "size %d ext column %d (%+v)", i, k, opt)
			}
		}
		require.Equal(t, want.Tree.Nodes, nodes, "tree nodes (%+v)", opt)
		require.Equal(t, want.Tree.Nodes[0], root, "root (%+v)", opt)
	}
}

func TestCommitShapes(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6))
	g := func(b, e, ord int) fri.GroupShape { return fri.GroupShape{BaseWidth: b, ExtWidth: e, Ordinal: ord} }
	cases := map[string][]shapeSpec{
		"single base column 2^0":  {{base: 1}},
		"single base column 2^10": append(make([]shapeSpec, 10), shapeSpec{base: 1}),
		"single ext column 2^13":  append(make([]shapeSpec, 13), shapeSpec{ext: 1}),
		"every size 2^0..2^14": func() []shapeSpec {
			s := make([]shapeSpec, 15)
			for i := range s {
				s[i] = shapeSpec{base: 1 + i%3, ext: i % 2}
			}
			return s
		}(),
		"ext only, gaps": {{ext: 2}, {}, {}, {ext: 1}, {}, {ext: 3}, {}, {}, {}, {}, {}, {}, {ext: 2}},
		"grouped": {
			{base: 2, groups: []fri.GroupShape{g(1, 0, 0), g(1, 0, 1)}},
			{base: 1, ext: 1, groups: []fri.GroupShape{g(1, 0, 2), g(0, 1, 3)}},
			{},
			{base: 2, ext: 1, groups: []fri.GroupShape{g(1, 1, 4), g(1, 0, 5)}},
			{}, {}, {}, {}, {},
			{base: 5, ext: 2, groups: []fri.GroupShape{g(2, 1, 6), g(3, 0, 7), g(0, 1, 8)}},
		},
		"grouped, ungrouped sizes mixed": {
			{base: 3},
			{}, {}, {}, {},
			{base: 4, ext: 2, groups: []fri.GroupShape{g(4, 0, 1), g(0, 2, 2)}},
			{},
			{base: 7, ext: 1},
		},
		"large 2^20 and 2^22": func() []shapeSpec {
			s := make([]shapeSpec, 23)
			s[20] = shapeSpec{base: 3, ext: 1}
			s[22] = shapeSpec{base: 2}
			return s
		}(),
	}
	for name, spec := range cases {
		t.Run(name, func(t *testing.T) { checkCommit(t, randomTable(rng, spec)) })
	}
}
