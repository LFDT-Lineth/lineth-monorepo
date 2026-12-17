package main

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/cmd/contract-fixtures/internal/aggregation"
	goethkzg "github.com/crate-crypto/go-eth-kzg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The generator refuses every finalization end the contract would reject, so
// a scenario cannot produce a fixture whose finalization L1 refuses for a
// reason the scenario did not intend.
func TestEndPosition(t *testing.T) {
	blob := anchor{step: 0, rollingHash: hash32{1}, lastPayloadLen: 100, lastIsBlob: true}
	calldata := anchor{step: 1, rollingHash: hash32{2}, lastPayloadLen: 100, lastIsBlob: false}
	at := func(step int) *int { return &step }
	tests := []struct {
		name    string
		anchors []anchor
		parent  state
		f       Finalize
		wantErr bool
	}{
		{name: "nothing submitted", parent: state{anchor: -1}, wantErr: true},
		{name: "whole blob", anchors: []anchor{blob}, parent: state{anchor: -1}},
		{name: "tail left in a blob", anchors: []anchor{blob}, parent: state{anchor: -1},
			f: Finalize{FinalCarryOverTailBytes: 99}},
		{name: "tail as long as the blob's payload", anchors: []anchor{blob}, parent: state{anchor: -1},
			f: Finalize{FinalCarryOverTailBytes: 100}, wantErr: true},
		{name: "tail on calldata", anchors: []anchor{blob, calldata}, parent: state{anchor: -1},
			f: Finalize{FinalCarryOverTailBytes: 1}, wantErr: true},
		{name: "same blob, tail shrinks", anchors: []anchor{blob},
			parent: state{anchor: 0, position: position{TailBytes: 50}}, f: Finalize{FinalCarryOverTailBytes: 10}},
		{name: "same blob, tail does not shrink", anchors: []anchor{blob},
			parent: state{anchor: 0, position: position{TailBytes: 50}}, f: Finalize{FinalCarryOverTailBytes: 50},
			wantErr: true},
		{name: "before the parent's transaction", anchors: []anchor{blob, calldata}, parent: state{anchor: 1},
			f: Finalize{EndsAtStep: at(0)}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &generator{anchors: tt.anchors, finalized: tt.parent}
			_, _, err := g.endPosition(tt.f)
			if tt.wantErr {
				require.ErrorIs(t, err, errPosition)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// Two runs write the same fixtures except the proofs, whose bytes gnark
// randomizes: a contract test that fails then fails on every run and on
// every machine with the same guest. The guest is one staged by
// scripts/stage-guest.sh:
//
//	GUEST=rollup-aggregation scripts/stage-guest.sh /tmp/guest
//	CONTRACT_FIXTURES_GUEST_DIR=/tmp/guest go test ./cmd/contract-fixtures -run Reproducible -v
func TestGenerateIsReproducible(t *testing.T) {
	dir := os.Getenv("CONTRACT_FIXTURES_GUEST_DIR")
	if dir == "" {
		t.Skip("set CONTRACT_FIXTURES_GUEST_DIR to a staged rollup-aggregation guest")
	}
	guest, err := aggregation.FindGuest(dir)
	require.NoError(t, err)
	kzg, err := goethkzg.NewContext4096Secure()
	require.NoError(t, err)
	s, err := readScenario("scenarios/01-one-blob-one-finalization.json")
	require.NoError(t, err)

	withoutProofs := func() string {
		fixtures, err := generate(context.Background(), s, guest, kzg)
		require.NoError(t, err)
		b, err := json.Marshal(fixtures)
		require.NoError(t, err)
		var v []map[string]any
		require.NoError(t, json.Unmarshal(b, &v))
		for _, f := range v {
			if resp, ok := f["Body"].(map[string]any)["response"].(map[string]any); ok {
				assert.NotEmpty(t, resp["proof"])
				delete(resp, "proof")
			}
		}
		out, err := json.Marshal(v)
		require.NoError(t, err)
		return string(out)
	}
	first := withoutProofs()
	assert.Equal(t, first, withoutProofs())
}
