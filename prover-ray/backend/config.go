package backend

import "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/conglomeration"

// Config holds startup parameters for [New]. All paths must be absolute or
// relative to the working directory of the process.
type Config struct {
	// CircuitBinPath is the path to RISCV-ZKC.bin, the compiled RISC-V VM
	// circuit. Loaded once at startup and reused across all proof requests.
	// Empty uses the embedded one, as the dev modes do.
	CircuitBinPath string

	// GuestsDir holds the guest ELFs, each found by [Job.GuestProgramID]
	// (see [guests.Store]). Required by every mode that runs a guest.
	GuestsDir string

	// Mode selects how a Job is proved; empty defaults to [ProverModeFull].
	Mode ProverMode

	// ShardSize is the number of executed RISC-V instructions per trace shard
	// (see zkcdriver.Settings.ShardSize). Zero disables sharding: the whole
	// execution is a single shard.
	//
	// With a non-zero ShardSize the in-shard message-bus check is off and the
	// bus balances only across shards, which a [conglomeration.Merger] must
	// check: [conglomeration.MockMerger] in dev-partial,
	// [conglomeration.RecursionMerger] in full, which needs sharding.
	ShardSize uint64

	// AssetsDir holds the keys of the gnark wrapper of the conglomeration root
	// (see package gnarkwrap), which full loads to prove an aggregation job.
	AssetsDir string

	// Targets lists the target verifiers full compiles a conglomeration root
	// for: the ones of the proof types this Core proves (see [TargetOf]).
	// Empty compiles them all.
	Targets []conglomeration.Target

	// ShardWorkers is the number of shards traced and proved at the same time.
	// Zero or one proves them one at a time. Each shard in progress needs its
	// own memory: about 30 to 35 GiB, on top of the trace checkpoints,
	// measured on the blocks listed in docs/prover-modes.md.
	ShardWorkers int

	// GoGen runs zkc Execute with gogen (Go code built with the Go toolchain on
	// PATH) instead of the interpreter: same output, much faster.
	GoGen bool
}
