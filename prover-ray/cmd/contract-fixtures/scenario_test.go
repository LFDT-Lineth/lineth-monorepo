package main

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// validScenario is the smallest scenario the tool accepts: one blob, then a
// finalization of one rollup of one block.
func validScenario() Scenario {
	return Scenario{
		Description: "one blob, one finalization",
		Start:       Start{BlockHash: hash32{1}},
		Steps: []Step{
			{Why: "post data", SubmitBlobs: &SubmitBlobs{PayloadSizes: []int{100}}},
			{Why: "finalize it", Finalize: &Finalize{Rollups: []Rollup{{Blocks: 1}}}},
		},
	}
}

// Each rule refuses a scenario whose fixtures the contract could reject, so a
// contract test failing on a fixture always means a real disagreement.
func TestScenarioCheck(t *testing.T) {
	require.NoError(t, validScenario().check())

	intp := func(i int) *int { return &i }
	tests := []struct {
		name   string
		change func(*Scenario)
		want   error
	}{
		{"no scenario description", func(s *Scenario) { s.Description = "" }, errNoDescription},
		{"no step description", func(s *Scenario) { s.Steps[0].Why = "" }, errNoDescription},
		{"zero start block hash", func(s *Scenario) { s.Start.BlockHash = hash32{} }, errStartBlockHash},
		{"two kinds in one step", func(s *Scenario) { s.Steps[0].SubmitCalldata = &SubmitCalldata{PayloadSize: 1} }, errStepKind},
		{"no kind", func(s *Scenario) { s.Steps[0].SubmitBlobs = nil }, errStepKind},
		{"no blob", func(s *Scenario) { s.Steps[0].SubmitBlobs.PayloadSizes = nil }, errPayloadSize},
		{"empty blob", func(s *Scenario) { s.Steps[0].SubmitBlobs.PayloadSizes = []int{0} }, errPayloadSize},
		{"blob over capacity", func(s *Scenario) {
			s.Steps[0].SubmitBlobs.PayloadSizes = []int{blobPayloadCapacity + 1}
		}, errPayloadSize},
		{"a blob before the last not full", func(s *Scenario) {
			s.Steps[0].SubmitBlobs.PayloadSizes = []int{100, 100}
		}, errBlobNotFull},
		{"empty calldata", func(s *Scenario) {
			s.Steps[0] = Step{Why: "x", SubmitCalldata: &SubmitCalldata{}}
		}, errPayloadSize},
		{"no rollup", func(s *Scenario) { s.Steps[1].Finalize.Rollups = nil }, errNoRollup},
		{"empty rollup", func(s *Scenario) { s.Steps[1].Finalize.Rollups[0].Blocks = 0 }, errNoBlocks},
		{"messaging block out of range", func(s *Scenario) {
			s.Steps[1].Finalize.Rollups[0] = Rollup{Blocks: 1, L2L1Messages: 1, MessagingBlocks: []uint16{2}}
		}, errMessagingBlocks},
		{"messaging blocks not increasing", func(s *Scenario) {
			s.Steps[1].Finalize.Rollups[0] = Rollup{Blocks: 3, L2L1Messages: 2, MessagingBlocks: []uint16{2, 2}}
		}, errMessagingBlocks},
		{"messages without a messaging block", func(s *Scenario) {
			s.Steps[1].Finalize.Rollups[0].L2L1Messages = 1
		}, errMessageCount},
		{"fewer messages than messaging blocks", func(s *Scenario) {
			s.Steps[1].Finalize.Rollups[0] = Rollup{Blocks: 2, L2L1Messages: 1, MessagingBlocks: []uint16{1, 2}}
		}, errMessageCount},
		{"tail too large", func(s *Scenario) {
			s.Steps[1].Finalize.FinalCarryOverTailBytes = maxCarryOverTail + 1
		}, errTailTooLarge},
		{"more forced transactions than blocks", func(s *Scenario) {
			s.Steps[1].Finalize.ProcessedFtx = 2
		}, errFtxCount},
		{"ends at a later step",func(s *Scenario) { s.Steps[1].Finalize.EndsAtStep = intp(1) }, errEndsAtStep},
		{"ends at a finalization", func(s *Scenario) {
			s.Steps = append(s.Steps, Step{Why: "again", Finalize: &Finalize{
				EndsAtStep: intp(1), Rollups: []Rollup{{Blocks: 1}},
			}})
		}, errEndsAtStep},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := validScenario()
			tt.change(&s)
			assert.ErrorIs(t, s.check(), tt.want)
		})
	}
}

// Every committed scenario passes the format checks, so a broken scenario
// fails in CI, which does not run the aggregation guest.
func TestCommittedScenariosAreValid(t *testing.T) {
	paths, err := filepath.Glob("scenarios/*.json")
	require.NoError(t, err)
	require.NotEmpty(t, paths)
	for _, path := range paths {
		_, err := readScenario(path)
		require.NoError(t, err, path)
	}
}
