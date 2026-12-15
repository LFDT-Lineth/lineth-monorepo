package backend

import (
	"encoding/csv"
	"os"
	"path/filepath"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/stretchr/testify/require"
)

// TestE2ESelectedShards parses shard lists, ranges and the default of every
// shard, and rejects a malformed list.
func TestE2ESelectedShards(t *testing.T) {
	for _, tc := range []struct {
		spec string
		n    uint
		want []uint
	}{
		{"", 3, []uint{0, 1, 2}},
		{"4", 10, []uint{4}},
		{"0-2,7", 10, []uint{0, 1, 2, 7}},
		{"7, 0-2, 1", 10, []uint{0, 1, 2, 7}},
		{"8-20", 10, []uint{8, 9}},
		{"12", 10, []uint{}},
	} {
		got, err := e2eSelectedShards(tc.spec, tc.n)
		require.NoError(t, err, tc.spec)
		require.ElementsMatch(t, tc.want, got, tc.spec)
	}
	for _, spec := range []string{"a", "1-b", "-3"} {
		_, err := e2eSelectedShards(spec, 10)
		require.Error(t, err, spec)
	}
}

// TestE2EColumnsCSV profiles a small system: a precomputed column, a trace
// column of round 1 and an extension column a compiler would add, with their
// felts and whether a proof commits them.
func TestE2EColumnsCSV(t *testing.T) {
	sys := wiop.NewSystemf("lineth-riscv")
	r0 := sys.NewRound()
	r1 := sys.NewRound()
	m := sys.NewDynamicModule(sys.Context.Childf("module-alu"), wiop.PaddingDirectionLeft)
	m.NewColumn(m.Context.Childf("column-a"), r1)
	m.NewExtensionColumn(sys.Context.Childf("global-quotient").Childf("m0").Childf("q-r2-s0"), r1)
	static := sys.NewSizedModule(sys.Context.Childf("module-range"), 4, wiop.PaddingDirectionNone)
	static.NewPrecomputedColumn(static.Context.Childf("column-value"), &wiop.ConcreteVector{})
	static.NewColumn(sys.Context.Childf("lookuptologderiv").Childf("group-0").Childf("M-0"), r0)

	path := filepath.Join(t.TempDir(), "columns.csv")
	require.NoError(t, e2eWriteColumnsCSV(path, sys))
	f, err := os.Open(path) //nolint:gosec // G304: test-controlled path
	require.NoError(t, err)
	defer func() { require.NoError(t, f.Close()) }()
	rows, err := csv.NewReader(f).ReadAll()
	require.NoError(t, err)
	// module, column, origin, round, extension, felts, committed_per_proof, evals
	require.Equal(t, [][]string{
		{"module", "column", "origin", "round", "extension", "felts", "committed_per_proof", "evals"},
		{"module-alu", "module-alu/column-a", e2eOriginZkc, "1", "false", "1", "true", "0"},
		{"module-alu", "global-quotient/m0/q-r2-s0", e2eOriginQuotient, "1", "true", "6", "true", "0"},
		{"module-range", "module-range/column-value", e2eOriginPrecomputed, "0", "false", "1", "false", "0"},
		{"module-range", "lookuptologderiv/group-0/M-0", e2eOriginMultiplic, "0", "false", "1", "true", "0"},
	}, rows)
}
