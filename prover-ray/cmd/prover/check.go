package main

import (
	"fmt"
	"os/exec"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
)

// use says how a prover mode treats a config setting.
type use int

const (
	// ignored: the mode never reads the setting. Setting it is a warning.
	ignored use = iota
	// optional: the mode uses the setting when it is set.
	optional
	// required: the mode does not work without the setting.
	required
)

// layers says on which layers the prover may start in a mode. A layer is false
// when every job of that layer would fail in the mode.
type layers struct{ execution, rollup, aggregation bool }

// modeLayers says on which layers each mode may run:
//
//	mode                 execution  rollup  aggregation
//	dev-mock             true       true    true
//	dev-zkvm             true       true    true
//	dev-partial          true       true    true
//	full                 true       true    true
//	dev-full-dummy-wrap  false      false   true
//
// It follows the "Status per layer" table of docs/prover-modes.md. full is not
// ready on any layer, but stays allowed while it is being built.
// Change a false to true when the mode starts to work on that layer.
var modeLayers = map[backend.ProverMode]layers{
	backend.ProverModeDevMock:    {execution: true, rollup: true, aggregation: true},
	backend.ProverModeDevZkVM:    {execution: true, rollup: true, aggregation: true},
	backend.ProverModeDevPartial: {execution: true, rollup: true, aggregation: true},
	backend.ProverModeFull:       {execution: true, rollup: true, aggregation: true},
	// Real proofs, but a dummy BN254 proof for L1.
	backend.ProverModeDevFullDummyWrap: {execution: false, rollup: false, aggregation: true},
}

// allows reports whether the prover may start for proof type t.
func (l layers) allows(t backend.ProofType) bool {
	switch t {
	case backend.ProofTypeL2Execution:
		return l.execution
	case backend.ProofTypeRollup:
		return l.rollup
	case backend.ProofTypeRollupAggregation:
		return l.aggregation
	}
	return false
}

// settings says how a mode treats execution.native_runner_bin and the
// top-level shard_size, shard_workers and gogen.
type settings struct{ nativeRunner, shardSize, shardWorkers, gogen use }

// modeSettings says how each mode treats these settings:
//
//	mode                 native_runner_bin  shard_size  shard_workers  gogen
//	dev-mock             ignored            ignored     ignored        ignored
//	dev-zkvm             optional           ignored     ignored        optional
//	dev-partial          optional           optional    optional       optional
//	full                 ignored            required    optional       optional
//	dev-full-dummy-wrap  ignored            required    optional       optional
//
// full requires shard_size: without sharding its proof is a shard proof,
// which no verifier of the next layer accepts.
var modeSettings = map[backend.ProverMode]settings{
	backend.ProverModeDevMock:    {nativeRunner: ignored, shardSize: ignored, shardWorkers: ignored, gogen: ignored},
	backend.ProverModeDevZkVM:    {nativeRunner: optional, shardSize: ignored, shardWorkers: ignored, gogen: optional},
	backend.ProverModeDevPartial: {nativeRunner: optional, shardSize: optional, shardWorkers: optional, gogen: optional},
	backend.ProverModeFull:       {nativeRunner: ignored, shardSize: required, shardWorkers: optional, gogen: optional},
	// As full: it runs on aggregation only.
	backend.ProverModeDevFullDummyWrap: {nativeRunner: ignored, shardSize: required, shardWorkers: optional, gogen: optional},
}

// sectionNames are the config sections of the proof types.
var sectionNames = map[backend.ProofType]string{
	backend.ProofTypeL2Execution:       "execution",
	backend.ProofTypeRollup:            "rollup",
	backend.ProofTypeRollupAggregation: "aggregation",
}

// checkPipeline checks the config of proof type t before any job runs. An
// error is a config that would fail every job. A warning is a setting that is
// set but ignored by the mode.
func checkPipeline(t backend.ProofType, p pipeline) (warnings []string, err error) {
	// 1. The mode must exist.
	allowed, knownLayers := modeLayers[p.mode]
	uses, knownSettings := modeSettings[p.mode]
	if !p.mode.Valid() || !knownLayers || !knownSettings {
		return nil, fmt.Errorf("invalid prover_mode %q for %s", p.mode, t)
	}

	// 2. The mode must be allowed on this layer (modeLayers).
	if !allowed.allows(t) {
		return nil, fmt.Errorf("%s.prover_mode %q is not supported yet: use dev-mock", sectionNames[t], p.mode)
	}

	// 3. When the mode uses the native runner (modeSettings), it must be a
	// program that can be run: a path, or a name found on PATH.
	runnerSet := p.nativeRunnerBin != ""
	if uses.nativeRunner != ignored && runnerSet {
		// The same lookup as the one that starts the runner.
		if _, err := exec.LookPath(p.nativeRunnerBin); err != nil {
			return nil, fmt.Errorf("execution.native_runner_bin: %w", err)
		}
	}

	// 4. gogen needs the Go toolchain on PATH, the same lookup as zkc's. It is on
	// by default, so a mode that ignores it does not warn.
	if uses.gogen != ignored && p.gogen {
		if _, err := exec.LookPath("go"); err != nil {
			return nil, fmt.Errorf("gogen needs the Go toolchain on PATH for %s (set gogen = false to use the "+
				"interpreter): %w", sectionNames[t], err)
		}
	}

	// 5. A required shard_size must be set.
	if uses.shardSize == required && p.shardSize == 0 {
		return nil, fmt.Errorf("shard_size must be set for %s.prover_mode %q", sectionNames[t], p.mode)
	}

	// 6. Aggregation in full proves the gnark wrapper of the root, with the
	// keys of assets_dir.
	if t == backend.ProofTypeRollupAggregation && p.mode == backend.ProverModeFull && p.assetsDir == "" {
		return nil, fmt.Errorf("assets_dir must be set for aggregation.prover_mode %q", p.mode)
	}

	// 7. Warn about each setting that is set but ignored by this pipeline.
	warn := func(key string) {
		warnings = append(warnings, fmt.Sprintf("%s is ignored in %s.prover_mode %q", key, sectionNames[t], p.mode))
	}
	if uses.shardSize == ignored && p.shardSize > 0 {
		warn("shard_size")
	}
	// One worker, the default, is one shard at a time: nothing to ignore.
	switch {
	case uses.shardWorkers == ignored && p.shardWorkers > 1:
		warn("shard_workers")
	case p.shardWorkers > 1 && p.shardSize == 0:
		warnings = append(warnings, "shard_workers is ignored without shard_size: there is one shard")
	}
	if uses.nativeRunner == ignored && runnerSet {
		warn("execution.native_runner_bin")
	}
	return warnings, nil
}
