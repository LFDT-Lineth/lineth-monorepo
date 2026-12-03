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
		Steps:    []e2eStep{{Name: "execute", Sec: 1}, {Name: "fast pass", Sec: 2}, {Name: "shards", Sec: 10}, {Name: "tail", Sec: 3}},
		Shards:   []e2eShard{{TraceSec: 1, ProveSec: 2}, {TraceSec: 1, ProveSec: 2}, {TraceSec: 1, ProveSec: 2}, {TraceSec: 1, ProveSec: 2}},
		Merges:   []e2eMerge{{Kind: "leaf", ProveSec: 2}, {Kind: "leaf", ProveSec: 2}, {Kind: "root", ProveSec: 1}},
		TotalSec: 16,
	}
	fieldOp := base
	fieldOp.Mode, fieldOp.NumShards, fieldOp.TotalSec = "field-op", 2, 8
	fieldOp.Shards = base.Shards[:2]
	fieldOp.Merges = []e2eMerge{{Kind: "leaf", ProveSec: 2}, {Kind: "root", ProveSec: 1}}
	failed := e2eRecord{Mode: "baseline", Block: "c.ssz", Result: "killed by SIGKILL | out of memory"}

	report := renderE2EReport("header", []string{"baseline", "field-op"}, []e2eRecord{base, fieldOp, failed})
	// Work: execute 1 + fast pass 2 + shards 4 × 3 + merges 2 + 2 + 1 = 20 s; 1 + 2 + 2 × 3 + 2 + 1 = 12 s.
	require.Contains(t, report, "| b.ssz | baseline | pass | 4 | 2 + 1 | 16.0 s | 20.0 s |")
	require.Contains(t, report, "| b.ssz | field-op | pass | 2 (-50%) | 1 + 1 | 8.0 s (-50%) | 12.0 s (-40%) |")
	require.Contains(t, report, "| c.ssz | baseline | killed by SIGKILL / out of memory |")
	require.Contains(t, report, "| Leaf merges | 2 | 1 (-50%) |")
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
