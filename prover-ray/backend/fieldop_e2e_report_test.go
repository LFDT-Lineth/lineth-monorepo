package backend

import (
	"strings"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/conglomeration"
	"github.com/stretchr/testify/require"
)

// TestRenderE2EReport renders a block run in two modes and a failed run with
// nothing measured, and checks the summary rows and the changes from the
// first mode.
func TestRenderE2EReport(t *testing.T) {
	base := e2eRecord{
		Mode: "baseline", Block: "b.ssz", Result: e2ePass, NumShards: 4, Columns: 100, Width: 200,
		Programs: []e2eProgram{
			{Kind: "leaf", Width: 9, Cells: 3_000_000, Chip: "witness", ChipRows: 3},
			{Kind: "internal", Width: 8, Cells: 2_000_000, Chip: "witness", ChipRows: 1},
		},
		Steps:    []e2eStep{{Name: "execute", Sec: 1}, {Name: "fast pass", Sec: 2}, {Name: "shards", Sec: 10}, {Name: "tail", Sec: 3}},
		Shards:   []e2eShard{{TraceSec: 1, ProveSec: 2}, {TraceSec: 1, ProveSec: 2}, {TraceSec: 1, ProveSec: 2}, {TraceSec: 1, ProveSec: 2}},
		Merges:   []e2eMerge{{Kind: "leaf", ProveSec: 2}, {Kind: "leaf", ProveSec: 2}, {Kind: "internal", ProveSec: 1}, {Kind: "root", ProveSec: 1}},
		TotalSec: 16,
	}
	fieldOp := base
	fieldOp.Mode, fieldOp.NumShards, fieldOp.TotalSec = "field-op", 2, 8
	var ops1, ops2 e2eFieldOpCounts
	ops1[1] = [3]uint64{10, 2, 1} // secp256k1 Fp
	ops2[1][0], ops2[8][0] = 3, 2 // and BLS12-381 Fp
	fieldOp.Shards = []e2eShard{{TraceSec: 1, ProveSec: 2, FieldOps: ops1}, {TraceSec: 1, ProveSec: 2, FieldOps: ops2}}
	fieldOp.Programs = []e2eProgram{
		{Kind: "leaf", Width: 12, Cells: 3_600_000, Chip: "witness", ChipRows: 4},
		{Kind: "internal", Width: 8, Cells: 2_000_000, Chip: "witness", ChipRows: 1},
	}
	fieldOp.Merges = []e2eMerge{{Kind: "leaf", ProveSec: 3}, {Kind: "root", ProveSec: 1}}
	failed := e2eRecord{Mode: "baseline", Block: "c.ssz", Result: "killed by SIGKILL | out of memory"}

	report := renderE2EReport("header", []string{"baseline", "field-op"}, []e2eRecord{base, fieldOp, failed})
	// Work: execute 1 + fast pass 2 + shards 4 × 3 + merges 2 + 2 + 1 + 1 = 21 s; 1 + 2 + 2 × 3 + 3 + 1 = 13 s.
	require.Contains(t, report, "| b.ssz | baseline | pass | 4 | 2 + 1 + 1 | 16.0 s | 21.0 s |")
	require.Contains(t, report, "| b.ssz | field-op | pass | 2 (-50%) | 1 + 0 + 1 | 8.0 s (-50%) | 13.0 s (-38%) |")
	require.Contains(t, report, "| c.ssz | baseline | killed by SIGKILL / out of memory | 0 | 0 + 0 + 0 |")
	require.Contains(t, report, "| Leaf merges | 2 | 1 (-50%) |")
	require.Contains(t, report, "| Leaf merge: prove (mean) | 2.00 s | 3.00 s (+50%) |")
	require.Contains(t, report, "| Internal merges | 1 | 0 (-100%) |")
	require.Contains(t, report, "| Root merge | 1.00 s | 1.00 s |")
	require.Contains(t, report, "| Field ops: MUL | 0 | 15 |")
	require.Contains(t, report, "| Field ops: DIV | 0 | 2 |")
	require.Contains(t, report, "| Field ops: SQRT | 0 | 1 |")
	require.Contains(t, report, "| leaf program: committed cells per proof | 3.0 M | 3.6 M (+20%) |")
	require.Contains(t, report, "| leaf program: opened width W | 9 | 12 (+33%) |")
	require.Contains(t, report, "| internal program: committed cells per proof | 2.0 M | 2.0 M |")
	require.Contains(t, report, "Largest chip of each baseline program, rows before padding (of 4194304): leaf witness 3; internal witness 1.")
	require.Contains(t, report, "Field ops of field-op by field (MUL / DIV / SQRT): secp256k1 Fp 13 / 2 / 1; BLS12-381 Fp 2 / 0 / 0.")
	require.NotContains(t, report, "Field ops of baseline")
	require.Equal(t, 2, strings.Count(report, "\n## "+"b.ssz")+strings.Count(report, "\n## c.ssz"))
}

// TestE2ECoverage checks the coverage of a merge: sorted, one kind, no shard
// twice.
func TestE2ECoverage(t *testing.T) {
	cov, err := e2eCoverage([]conglomeration.Node{{Coverage: []uint{3, 4}}, {Coverage: []uint{0}}})
	require.NoError(t, err)
	require.Equal(t, []uint{0, 3, 4}, cov)
	_, err = e2eCoverage([]conglomeration.Node{{Coverage: []uint{1}}, {Coverage: []uint{1}}})
	require.ErrorContains(t, err, "covered twice")
	_, err = e2eCoverage([]conglomeration.Node{{Coverage: []uint{1}}, {Kind: conglomeration.Merged, Coverage: []uint{2}}})
	require.ErrorContains(t, err, "different kinds")
	_, err = e2eCoverage(nil)
	require.Error(t, err)
}
