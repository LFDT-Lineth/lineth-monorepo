package backend

import (
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/consensys/gnark/backend/plonk"
	"github.com/consensys/gnark/constraint"
)

// GnarkAssets holds a pre-loaded BN254 PLONK constraint system and proving key
// (loaded and verified at startup from `assets_dir`) so aggregation proving
// does not compile the gnark wrapper circuit at startup.
type GnarkAssets struct {
	CCS constraint.ConstraintSystem
	PK  plonk.ProvingKey
}

// Config holds startup parameters for [New]. All paths must be absolute or
// relative to the working directory of the process.
type Config struct {
	// GuestsDir holds the guest ELFs, each found by [Job.GuestProgramID]
	// (see [guests.Store]). Required by every mode that runs a guest.
	GuestsDir string

	// Mode selects how a Job is proved; empty defaults to [ProverModeFull].
	Mode ProverMode

	// Profile supplies the circuit-shaping parameters (shard sizes and PCS
	// options). When zero, [New] selects [profile.ForMode] for modes that
	// compile circuits ("full" and "dev-partial"). Non-zero profiles are
	// intended for Go tests (e.g. [profile.Test]) and are rejected for modes
	// without circuits.
	Profile profile.SystemProfile

	// ShardWorkers is the number of shards traced and proved at the same time.

	// Zero or one proves them one at a time. Each shard in progress needs its
	// own memory: about 30 to 35 GiB, on top of the trace checkpoints,
	// measured on the blocks listed in docs/prover-modes.md.
	ShardWorkers int

	// GoGen runs zkc Execute with gogen (Go code built with the Go toolchain on
	// PATH) instead of the interpreter: same output, much faster.
	GoGen bool

	// GnarkAssets supplies pre-loaded, verified BN254 PLONK assets (.ccs and
	// .pk) for rollup-aggregation proving. Required for aggregation in full
	// mode; optional in dev-partial (when nil, dev-partial falls back to
	// in-memory devmode setup).
	GnarkAssets *GnarkAssets
}
