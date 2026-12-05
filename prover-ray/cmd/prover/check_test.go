package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCheckPipeline_Rejects checks the configs that would fail every job.
func TestCheckPipeline_Rejects(t *testing.T) {
	cases := map[string]struct {
		typ     backend.ProofType
		p       pipeline
		wantErr string
	}{
		"invalid mode": {
			backend.ProofTypeL2Execution, pipeline{mode: "bogus"}, "invalid prover_mode \"bogus\"",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := checkPipeline(tc.typ, tc.p)
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}

// TestCheckPipeline_Accepts checks the configs that work, with no warning.
func TestCheckPipeline_Accepts(t *testing.T) {
	cases := map[string]struct {
		typ backend.ProofType
		p   pipeline
	}{
		"execution in dev-mock":          {backend.ProofTypeL2Execution, pipeline{mode: backend.ProverModeDevMock}},
		"execution in dev-zkvm":          {backend.ProofTypeL2Execution, pipeline{mode: backend.ProverModeDevZkVM}},
		"execution in dev-partial":       {backend.ProofTypeL2Execution, pipeline{mode: backend.ProverModeDevPartial}},
		"dev-partial, sharded":           {backend.ProofTypeL2Execution, pipeline{mode: backend.ProverModeDevPartial, shardSize: 500000}},
		"full, sharded":                  {backend.ProofTypeL2Execution, pipeline{mode: backend.ProverModeFull, shardSize: 500000}},
		"rollup in dev-mock":             {backend.ProofTypeRollup, pipeline{mode: backend.ProverModeDevMock}},
		"rollup in dev-zkvm":             {backend.ProofTypeRollup, pipeline{mode: backend.ProverModeDevZkVM}},
		"rollup in dev-partial, sharded": {backend.ProofTypeRollup, pipeline{mode: backend.ProverModeDevPartial, shardSize: 500000}},
		"aggregation in dev-mock":        {backend.ProofTypeRollupAggregation, pipeline{mode: backend.ProverModeDevMock}},
		"aggregation in dev-zkvm":        {backend.ProofTypeRollupAggregation, pipeline{mode: backend.ProverModeDevZkVM}},
		"aggregation in dev-partial, sharded": {
			backend.ProofTypeRollupAggregation, pipeline{mode: backend.ProverModeDevPartial, shardSize: 500000},
		},
		// full is not ready on any layer, but stays startable while it is built.
		"aggregation in full": {backend.ProofTypeRollupAggregation, pipeline{mode: backend.ProverModeFull}},
		"dev-partial, 10 shard workers": {
			backend.ProofTypeL2Execution, pipeline{mode: backend.ProverModeDevPartial, shardSize: 500000, shardWorkers: 10},
		},
		"full, 10 shard workers": {
			backend.ProofTypeL2Execution, pipeline{mode: backend.ProverModeFull, shardSize: 500000, shardWorkers: 10},
		},
		// One worker is the default, one shard at a time: nothing is ignored.
		"one shard worker without shard_size": {
			backend.ProofTypeL2Execution, pipeline{mode: backend.ProverModeDevPartial, shardWorkers: 1},
		},
		"one shard worker in dev-mock": {
			backend.ProofTypeL2Execution, pipeline{mode: backend.ProverModeDevMock, shardWorkers: 1},
		},
		"one shard worker in dev-zkvm": {
			backend.ProofTypeL2Execution, pipeline{mode: backend.ProverModeDevZkVM, shardWorkers: 1},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			warnings, err := checkPipeline(tc.typ, tc.p)
			require.NoError(t, err)
			assert.Empty(t, warnings)
		})
	}
}

// TestCheckPipeline_Warns checks the settings a mode ignores.
func TestCheckPipeline_Warns(t *testing.T) {
	cases := map[string]struct {
		p    pipeline
		want string
	}{
		"shard_size in dev-mock": {
			pipeline{mode: backend.ProverModeDevMock, shardSize: 500000},
			"shard_size is ignored in execution.prover_mode \"dev-mock\"",
		},
		"shard_size in dev-zkvm": {
			pipeline{mode: backend.ProverModeDevZkVM, shardSize: 500000},
			"shard_size is ignored in execution.prover_mode \"dev-zkvm\"",
		},
		"shard_workers in dev-mock": {
			pipeline{mode: backend.ProverModeDevMock, shardWorkers: 10},
			"shard_workers is ignored in execution.prover_mode \"dev-mock\"",
		},
		"shard_workers in dev-zkvm": {
			pipeline{mode: backend.ProverModeDevZkVM, shardWorkers: 10},
			"shard_workers is ignored in execution.prover_mode \"dev-zkvm\"",
		},
		"shard_workers without shard_size": {
			pipeline{mode: backend.ProverModeDevPartial, shardWorkers: 10},
			"shard_workers is ignored without shard_size: there is one shard",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			warnings, err := checkPipeline(backend.ProofTypeL2Execution, tc.p)
			require.NoError(t, err)
			assert.Equal(t, []string{tc.want}, warnings)
		})
	}
}

// TestCheckPipeline_GoGen checks that gogen needs the Go toolchain on PATH, except in dev-mock.
func TestCheckPipeline_GoGen(t *testing.T) {
	const needsGo = "gogen needs the Go toolchain"
	noGo := t.TempDir()
	withGo := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(withGo, "go"), []byte("#!/bin/sh\n"), 0o700)) //nolint:gosec // G306: test stub

	execution, rollup := backend.ProofTypeL2Execution, backend.ProofTypeRollup
	cases := map[string]struct {
		path    string
		typ     backend.ProofType
		p       pipeline
		wantErr string
	}{
		"dev-zkvm without go":       {noGo, execution, pipeline{mode: backend.ProverModeDevZkVM, gogen: true}, needsGo},
		"dev-partial without go":    {noGo, execution, pipeline{mode: backend.ProverModeDevPartial, gogen: true}, needsGo},
		"full without go":           {noGo, execution, pipeline{mode: backend.ProverModeFull, gogen: true}, needsGo},
		"rollup in full without go": {noGo, rollup, pipeline{mode: backend.ProverModeFull, gogen: true}, needsGo},
		"dev-zkvm with go":          {withGo, execution, pipeline{mode: backend.ProverModeDevZkVM, gogen: true}, ""},
		"gogen off without go":      {noGo, execution, pipeline{mode: backend.ProverModeDevZkVM, gogen: false}, ""},
		"dev-mock without go":       {noGo, execution, pipeline{mode: backend.ProverModeDevMock, gogen: true}, ""},
		"rollup in dev-mock":        {noGo, rollup, pipeline{mode: backend.ProverModeDevMock, gogen: true}, ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("PATH", tc.path)
			warnings, err := checkPipeline(tc.typ, tc.p)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				assert.NotContains(t, err.Error(), "execution.gogen", "gogen is a top-level setting")
				return
			}
			require.NoError(t, err)
			assert.Empty(t, warnings, "gogen is on by default, so a mode that ignores it does not warn")
		})
	}
}

// TestPipelineFor_GoGen checks that the top-level gogen reaches every pipeline.
func TestPipelineFor_GoGen(t *testing.T) {
	cfg := &config.Config{
		GoGen:       true,
		Execution:   config.Execution{ProverMode: string(backend.ProverModeDevZkVM)},
		Rollup:      config.Pipeline{ProverMode: string(backend.ProverModeDevMock)},
		Aggregation: config.Pipeline{ProverMode: string(backend.ProverModeDevMock)},
	}
	for _, typ := range proofTypes {
		p, ok := pipelineFor(cfg, typ)
		require.True(t, ok, "%s should be configured", typ)
		assert.True(t, p.gogen, "%s should use the top-level gogen", typ)
	}
}

// TestModeTables_CoverEveryMode checks that every valid mode is in both
// tables, and only valid modes: a mode missing from one is rejected as invalid.
func TestModeTables_CoverEveryMode(t *testing.T) {
	modes := []backend.ProverMode{
		backend.ProverModeDevMock, backend.ProverModeDevZkVM, backend.ProverModeDevPartial, backend.ProverModeFull,
	}
	for mode := range modeLayers {
		assert.True(t, mode.Valid(), "%s is in modeLayers but is not a valid mode", mode)
	}
	for mode := range modeSettings {
		assert.True(t, mode.Valid(), "%s is in modeSettings but is not a valid mode", mode)
	}
	for _, mode := range modes {
		assert.Contains(t, modeLayers, mode)
		assert.Contains(t, modeSettings, mode)
	}
}

// invalidModeConfig writes a config whose execution pipeline has an unknown
// prover mode, so every execution job would fail.
func invalidModeConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	require.NoError(t, os.WriteFile(path, []byte("version = \"t\"\n"+
		"[execution]\nprover_mode = \"bogus\"\nrequests_root_dir = \""+dir+"\"\n"+
		"[aggregation]\nprover_mode = \"dev-mock\"\nrequests_root_dir = \""+dir+"\"\n"), 0o600))
	return path
}

// TestPipelineQueues checks that the queue adapter rejects at startup a
// pipeline that would fail every job, and returns the queues of a config that
// works.
func TestPipelineQueues(t *testing.T) {
	path := invalidModeConfig(t)
	cfg, err := config.NewConfigFromFile(path)
	require.NoError(t, err)
	_, err = pipelineQueues(cfg, path)
	require.ErrorContains(t, err, "invalid config")
	require.ErrorContains(t, err, "invalid prover_mode \"bogus\"")

	cfg.Execution.ProverMode = string(backend.ProverModeDevMock)
	queues, err := pipelineQueues(cfg, path)
	require.NoError(t, err)
	assert.Len(t, queues, 2, "execution and aggregation are configured")
}

// TestRunProve_RejectsInvalidConfig checks that a one-shot prove rejects the
// same config before it runs the job.
func TestRunProve_RejectsInvalidConfig(t *testing.T) {
	path := invalidModeConfig(t)
	in := filepath.Join(t.TempDir(), "1-1-getZkL2ExecutionProofV1.json")
	require.NoError(t, os.WriteFile(in, []byte("{}"), 0o600))

	err := run([]string{cmdProve, flagConfig, path, flagIn, in, flagOut, filepath.Join(t.TempDir(), "out.json")})
	require.ErrorContains(t, err, "invalid config")
	require.ErrorContains(t, err, "invalid prover_mode \"bogus\"")
}

// TestLayers_Allows checks that a mode runs only on the layers its row allows.
func TestLayers_Allows(t *testing.T) {
	aggregationOnly := layers{aggregation: true}
	assert.False(t, aggregationOnly.allows(backend.ProofTypeL2Execution))
	assert.False(t, aggregationOnly.allows(backend.ProofTypeRollup))
	assert.True(t, aggregationOnly.allows(backend.ProofTypeRollupAggregation))
	assert.False(t, aggregationOnly.allows(backend.ProofType("blob")), "an unknown proof type is never allowed")
}
