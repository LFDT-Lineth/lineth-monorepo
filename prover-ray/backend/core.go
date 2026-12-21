package backend

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/predecoding"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/guests"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/conglomeration"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion/verifier"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets/gnark"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/messagebus"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/LFDT-Lineth/zkc/pkg/util"
	"github.com/LFDT-Lineth/zkc/pkg/util/collection/bit"
	"github.com/LFDT-Lineth/zkc/pkg/zkc/vm"
	"github.com/consensys/gnark/backend/plonk"
	"github.com/sirupsen/logrus"
	"golang.org/x/crypto/sha3"
	"golang.org/x/sync/errgroup"
)

// ErrNotImplemented is returned by stubs that are not yet wired up.
var ErrNotImplemented = errors.New("not yet implemented")

// wiopSystemName names the wiop constraint system built in [New].
const wiopSystemName = "lineth-riscv"

// guestOutputMemory and guestLogMemory are the ZkC Execute output-map keys
// carrying the guest's wire output: the hash in the former, the schema id and
// public inputs in the latter.
const (
	guestOutputMemory = "guest_output"
	guestLogMemory    = "guest_log"
)

// Spec frame of the guest output: schema id 0x0003 (l2-execution), 0x0005
// (rollup) or 0x0007 (rollup-aggregation).
const (
	l2ExecutionOutputSchemaID = 0x0003
	rollupOutputSchemaID      = 0x0005
	aggregationOutputSchemaID = 0x0007
	guestOutputSchemaIDSize   = 2
	guestOutputHashSize       = 32
)

// outputSchemaID returns the schema id of the guest output for proof type t.
func outputSchemaID(t ProofType) (uint16, error) {
	switch t {
	case ProofTypeL2Execution:
		return l2ExecutionOutputSchemaID, nil
	case ProofTypeRollup:
		return rollupOutputSchemaID, nil
	case ProofTypeRollupAggregation:
		return aggregationOutputSchemaID, nil
	}
	return 0, fmt.Errorf("no guest output format for proof type %q: %w", t, ErrNotImplemented)
}

// Core is the shared proving kernel. Initialize once via [New]; it is
// safe for concurrent use after that; each [Prove] call gets its own
// wiop.Runtime.
type Core struct {
	cfg     Config
	mode    ProverMode
	profile profile.SystemProfile
	sys     *wiop.System
	driver  *zkcdriver.ZkCDriver
	guests  guests.Store

	// merger runs the merges of the conglomeration tree over the shard proofs,
	// roots its per-target root merges. dev-partial populates both eagerly with
	// [conglomeration.MockMerger]. full builds merger and each target root
	// lazily under mergerMu on first use so startup and single-target proving
	// do not compile unused recursion programs.
	mergerMu        sync.Mutex
	merger          conglomeration.Merger
	recursionMerger *conglomeration.RecursionMerger
	roots           map[targets.Target]conglomeration.Finalizer

	// binaryFile is the compiled R5 arithmetization, used by dev-zkvm to run the
	// guest under ZkC Execute (the no-trace path). nil outside dev-zkvm.
	binaryFile *zkcdriver.BinaryFile

	// gogen keeps the gogen binaries compiled for this Core until [Core.Close].
	// nil when gogen is off.
	gogen *vm.GoGenManager
}

// guestProgram is a guest ELF mapped and predecoded for ZkC.
type guestProgram struct {
	program predecoding.Program
	decoded predecoding.DecodedProgram
}

// parseGuest maps and predecodes a guest ELF.
func parseGuest(elf []byte) (guestProgram, error) {
	program, err := predecoding.Load(bytes.NewReader(elf))
	if err != nil {
		return guestProgram{}, fmt.Errorf("extracting ELF blobs: %w", err)
	}
	decoded, err := predecoding.Predecode(program)
	if err != nil {
		return guestProgram{}, fmt.Errorf("predecoding guest ELF: %w", err)
	}
	return guestProgram{program: program, decoded: decoded}, nil
}

// loadGuest loads the guest ELF whose Program ID is id from the guests folder.
func (c *Core) loadGuest(id [32]byte) (guestProgram, error) {
	elf, err := c.guests.Load(id)
	if err != nil {
		return guestProgram{}, err
	}
	g, err := parseGuest(elf)
	if err != nil {
		return guestProgram{}, fmt.Errorf("guest 0x%x: %w", id[:], err)
	}
	return g, nil
}

// New compiles the R5 arithmetization embedded in the prover, calls
// [zkcdriver.NewZkCDriver] to define all columns and constraints, and returns a
// [Core] ready to prove. The guest ELF is loaded per job, from
// [Job.GuestProgramID].
func New(cfg Config) (*Core, error) {
	mode := cfg.Mode
	if mode == "" {
		mode = ProverModeFull
	}
	if !mode.Valid() {
		return nil, fmt.Errorf("invalid prover mode %q", cfg.Mode)
	}
	if cfg.GnarkAssets != nil && (cfg.GnarkAssets.CCS == nil || cfg.GnarkAssets.PK == nil) {
		return nil, fmt.Errorf("gnark assets require both CCS and PK")
	}
	// dev-mock runs no guest, so it compiles no circuit and loads no guest ELF.
	if !mode.needsArtifacts() {
		if !cfg.Profile.IsZero() {
			return nil, fmt.Errorf("prover mode %q does not use a system profile", mode)
		}
		return &Core{cfg: cfg, mode: mode}, nil
	}
	if cfg.GuestsDir == "" {
		return nil, fmt.Errorf("guests folder must be set for prover mode %q", mode)
	}

	// dev-zkvm runs the guest under ZkC Execute (no trace, no AIR), so it needs
	// the compiled arithmetization and the guest ELF but not the wiop system,
	// driver, or public-output columns the proving modes build.
	if mode == ProverModeDevZkVM {
		if !cfg.Profile.IsZero() {
			return nil, fmt.Errorf("prover mode %q does not use a system profile", mode)
		}
		return newDevZkVM(cfg, mode)
	}

	prof := cfg.Profile
	if prof.IsZero() {
		var err error
		prof, err = profile.ForMode(string(mode))
		if err != nil {
			return nil, err
		}
	}
	if err := prof.Validate(); err != nil {
		return nil, fmt.Errorf("invalid system profile: %w", err)
	}

	if mode == ProverModeDevPartial {
		return newDevPartial(cfg, mode, prof)
	}
	return newFull(cfg, mode, prof)
}

// validateFullProfile checks the invariants required by full proving and
// full-mode root compilation: sharding enabled, shard/node PCS options, and at
// least one root target.
func validateFullProfile(prof profile.SystemProfile) error {
	if err := prof.Validate(); err != nil {
		return fmt.Errorf("invalid system profile: %w", err)
	}
	if !prof.Sharded() {
		return fmt.Errorf("profile %q has sharding disabled; full mode requires sharding", prof.Name)
	}
	if prof.Shard == nil {
		return fmt.Errorf("profile %q has no shard PCS options for full mode", prof.Name)
	}
	if prof.Node == nil {
		return fmt.Errorf("profile %q has no node PCS options for full mode", prof.Name)
	}
	if len(prof.Roots) == 0 {
		return fmt.Errorf("profile %q has no root PCS options for full mode", prof.Name)
	}
	return nil
}

// compileFullShardSystem compiles the R5 shard wiop system and ZkC driver for
// prof. Shared between [newFull] and [BuildRootSystem] so asset generation and
// proving compile the exact same shard system.
func compileFullShardSystem(prof profile.SystemProfile) (*wiop.System, *zkcdriver.ZkCDriver, error) {
	sys, driver, err := newR5Driver(prof.ShardingStrategy())
	if err != nil {
		return nil, nil, err
	}

	// Must run after the arithmetization is defined, so the guest_output columns
	// and the program round exist, and before the compiler passes, which
	// discharge the guest-output openings and commit the program round that the
	// program VK cells read.
	risc5.RegisterPublicInputs(sys)

	// Shared randomness is off: no preflight computes γ yet. Unsound: the bus
	// coins then depend on round 0 only, not on the trace.
	//
	// The PCS options come from prof.Shard (size-oblivious, the opening the
	// in-machine verifier of the leaf program verifies).
	if err := compilers.CompileFull(sys,
		compilers.ConfigureMessageBus(messagebus.WithoutSharedRandomness()),
		compilers.ConfigurePCS(prof.Shard...),
	); err != nil {
		return nil, nil, fmt.Errorf("compiling the wiop system: %w", err)
	}

	risc5.CheckPublicInputs(sys)
	return sys, driver, nil
}

// BuildRootSystem compiles the R5 shard system, the real recursion merger
// (using [verifier.New]), and the root system for target under prof. It is
// used by verifier asset generation so emitted verifier systems match the
// exact root system produced by full-mode proving.
func BuildRootSystem(prof profile.SystemProfile, target targets.Target) (*wiop.System, error) {
	if err := validateFullProfile(prof); err != nil {
		return nil, err
	}
	rootOpts, ok := prof.Roots[target]
	if !ok {
		return nil, fmt.Errorf("profile %q has no root PCS options for target %q", prof.Name, target)
	}
	sys, _, err := compileFullShardSystem(prof)
	if err != nil {
		return nil, err
	}
	merger, err := conglomeration.NewRecursionMerger(
		sys, prof.Arities, verifier.New, compilers.ConfigurePCS(prof.Node...),
	)
	if err != nil {
		return nil, fmt.Errorf("building recursion merger: %w", err)
	}
	root, err := merger.NewRoot(compilers.ConfigurePCS(rootOpts...))
	if err != nil {
		return nil, fmt.Errorf("building %s root: %w", target, err)
	}
	return root.System(), nil
}

// newFull builds a Core that proves: the R5 arithmetization and its public
// inputs, compiled with the shard PCS options from prof. The recursion merger
// and per-target roots are compiled lazily on first use.
func newFull(cfg Config, mode ProverMode, prof profile.SystemProfile) (*Core, error) {
	if err := validateFullProfile(prof); err != nil {
		return nil, err
	}
	sys, driver, err := compileFullShardSystem(prof)
	if err != nil {
		return nil, err
	}

	gogen := newGoGenManager(cfg)
	if gogen != nil {
		driver.TracingConfig = driver.TracingConfig.WithGoGen(util.Some(gogen))
	}
	return &Core{
		cfg:     cfg,
		mode:    mode,
		profile: prof,
		sys:     sys,
		driver:  driver,
		guests:  guests.Store{Dir: cfg.GuestsDir},
		roots:   make(map[targets.Target]conglomeration.Finalizer),
		gogen:   gogen,
	}, nil
}

// ensureMergerLocked initializes c.merger (and c.recursionMerger in full mode)
// if not yet built. Caller must hold c.mergerMu.
func (c *Core) ensureMergerLocked() (conglomeration.Merger, error) {
	if c.merger != nil {
		return c.merger, nil
	}
	rm, err := conglomeration.NewRecursionMerger(
		c.sys, c.profile.Arities, verifier.New, compilers.ConfigurePCS(c.profile.Node...),
	)
	if err != nil {
		return nil, fmt.Errorf("building recursion merger: %w", err)
	}
	c.merger = rm
	c.recursionMerger = rm
	return c.merger, nil
}

// ensureMerger returns c's conglomeration merger, compiling it lazily in full mode.
func (c *Core) ensureMerger() (conglomeration.Merger, error) {
	c.mergerMu.Lock()
	defer c.mergerMu.Unlock()
	return c.ensureMergerLocked()
}

// rootFor returns the root finalizer for target, compiling the recursion merger
// and target root lazily in full mode.
func (c *Core) rootFor(target targets.Target) (conglomeration.Finalizer, error) {
	c.mergerMu.Lock()
	defer c.mergerMu.Unlock()
	if r, ok := c.roots[target]; ok {
		return r, nil
	}
	if _, err := c.ensureMergerLocked(); err != nil {
		return nil, err
	}
	if c.recursionMerger == nil {
		return nil, fmt.Errorf("no root configured for target %q", target)
	}
	rootOpts, ok := c.profile.Roots[target]
	if !ok {
		return nil, fmt.Errorf("profile %q has no root PCS options for target %q", c.profile.Name, target)
	}
	r, err := c.recursionMerger.NewRoot(compilers.ConfigurePCS(rootOpts...))
	if err != nil {
		return nil, fmt.Errorf("building %s root: %w", target, err)
	}
	if c.roots == nil {
		c.roots = make(map[targets.Target]conglomeration.Finalizer)
	}
	c.roots[target] = r
	return r, nil
}

// newGoGenManager returns the gogen manager of a Core, or nil when gogen is off.
// zkc uses it for Execute and, with sharding, for the tracing fast pass that
// records the shard checkpoints.
func newGoGenManager(cfg Config) *vm.GoGenManager {
	if !cfg.GoGen {
		return nil
	}
	return vm.NewGoGenManager()
}

// Close removes the gogen binaries the Core compiled. It returns nil when
// gogen is off.
func (c *Core) Close() error {
	if c.gogen == nil {
		return nil
	}
	return c.gogen.Close()
}

// checkShardIndexes returns a sorted copy of the shard indexes, rejecting
// duplicates and, without sharding, any shard other than 0.
func checkShardIndexes(indexes []uint, sharded bool) ([]uint, error) {
	indexes = slices.Sorted(slices.Values(indexes))
	for k, i := range indexes {
		if k > 0 && indexes[k-1] == i {
			return nil, fmt.Errorf("duplicate shard index %d", i)
		}
		if !sharded && i != 0 {
			return nil, fmt.Errorf("shard index %d requires sharding", i)
		}
	}
	return indexes, nil
}

// newDevZkVM builds an Execute-only Core: the compiled R5 arithmetization,
// without the wiop system, driver, or AIR the proving modes construct.
// dev-zkvm uses [zkcdriver.BinaryFile.Execute], the no-trace path, so those are
// unnecessary.
func newDevZkVM(cfg Config, mode ProverMode) (*Core, error) {
	binf, err := embedded.CompiledBinaryFile()
	if err != nil {
		return nil, fmt.Errorf("compiling R5 arithmetization: %w", err)
	}

	return &Core{
		cfg:        cfg,
		mode:       mode,
		guests:     guests.Store{Dir: cfg.GuestsDir},
		binaryFile: binf,
		gogen:      newGoGenManager(cfg),
	}, nil
}

// newR5Driver compiles the R5 arithmetization embedded in the prover and defines
// its columns and constraints in a new system.
func newR5Driver(sharding vm.ShardingStrategy) (*wiop.System, *zkcdriver.ZkCDriver, error) {
	binf, err := embedded.CompiledBinaryFile()
	if err != nil {
		return nil, nil, fmt.Errorf("compiling R5 arithmetization: %w", err)
	}
	bin, err := binf.MarshalBinary()
	if err != nil {
		return nil, nil, fmt.Errorf("encoding R5 arithmetization: %w", err)
	}

	sys := wiop.NewSystemf(wiopSystemName)
	sys.NewRound()

	// round 0 is reserved for the idential data, variable data per shard goes to round 1
	settings := zkcdriver.Settings{TraceRound: 1, Sharding: sharding}
	return sys, zkcdriver.NewZkCDriver(sys, settings, bytes.NewReader(bin)), nil
}

// newDevPartial builds a Core that checks the trace: the R5 arithmetization and
// its public inputs, compiled as in full but without a PCS, so that proving a
// trace commits to nothing and checks it against every constraint. Its proofs
// are devmode proofs.
func newDevPartial(cfg Config, mode ProverMode, prof profile.SystemProfile) (*Core, error) {
	sys, driver, err := newR5Driver(prof.ShardingStrategy())
	if err != nil {
		return nil, err
	}
	risc5.RegisterPublicInputs(sys)
	// Every pass but the PCS, as in full. Without a PCS no column data enters
	// the transcript, so every coin is fixed and the same on every shard: fine
	// to check our own trace, not a proof.
	if err := compilers.CompileFull(sys,
		compilers.ConfigureMessageBus(messagebus.WithoutSharedRandomness()),
		compilers.WithoutPCS(),
	); err != nil {
		return nil, fmt.Errorf("compiling the wiop system: %w", err)
	}
	risc5.CheckPublicInputs(sys)

	gogen := newGoGenManager(cfg)
	if gogen != nil {
		driver.TracingConfig = driver.TracingConfig.WithGoGen(util.Some(gogen))
	}

	// Without sharding the single shard checks its own message bus; with it,
	// the mock merger checks the bus across the shards.
	mock, err := conglomeration.NewMockMerger(sys, prof.Arities)
	if err != nil {
		return nil, fmt.Errorf("building mock merger: %w", err)
	}

	return &Core{
		cfg:     cfg,
		mode:    mode,
		profile: prof,
		sys:     sys,
		driver:  driver,
		guests:  guests.Store{Dir: cfg.GuestsDir},
		merger:  mock,
		roots: map[targets.Target]conglomeration.Finalizer{
			targets.Zig:   mock,
			targets.Gnark: mock,
		},
		gogen: gogen,
	}, nil
}

// devVerifierHash is the VERIFIER_HASH() of IntegrationTestTrueVerifier, the
// L1 verifier of the local deployments: keccak256("IntegrationTestTrueVerifier").
var devVerifierHash = [32]byte(keccak256([]byte("IntegrationTestTrueVerifier")))

// Prove runs a single [Job] and returns its [Result]. Each mode is dispatched
// here; modes that cannot run yet return their blocker error.
func (c *Core) Prove(ctx context.Context, job Job) Result {
	var result Result
	switch c.mode {
	case ProverModeDevMock:
		result = c.proveDevMock(job)
	case ProverModeDevZkVM:
		result = c.proveDevZkVM(job)
	case ProverModeDevPartial:
		result = c.proveDevPartial(ctx, job)
	case ProverModeFull:
		return c.proveFull(ctx, job)
	default:
		return failResult(job.ID, fmt.Errorf("unknown prover mode %q: %w", c.mode, ErrNotImplemented))
	}
	if result.Status == ResultStatusOK && job.Type == ProofTypeRollupAggregation {
		result.VerifierHash = devVerifierHash
	}
	return result
}

// proveDevMock returns a placeholder result: success, a marker proof, no guest
// output, and for an aggregation job zero public inputs except EndBlockNumber,
// which the coordinator reads from the aggregation response. It runs no guest
// and ignores Payload.
func (c *Core) proveDevMock(job Job) Result {
	result := Result{
		JobID:      job.ID,
		Status:     ResultStatusOK,
		ProofBytes: DevMarkerProof(ProverModeDevMock),
	}
	if job.Type == ProofTypeRollupAggregation {
		result.AggregationPublicInputs.EndBlockNumber = job.EndBlock
	}
	return result
}

// proveDevZkVM runs the guest under ZkC Execute and returns its output, the
// public inputs decoded from it for an aggregation job, and a devmode proof of
// the output hash, the same proof format as dev-partial but with no trace
// check. Payload is the guest input: the extended (0x0002) input, or the
// rollup (0x0004) or aggregation (0x0006) input.
func (c *Core) proveDevZkVM(job Job) Result {
	g, err := c.loadGuest(job.GuestProgramID)
	if err != nil {
		return failResult(job.ID, err)
	}
	inputs, err := c.encodeGuestInputs(job, g)
	if err != nil {
		return failResult(job.ID, fmt.Errorf("building inputs: %w", err))
	}

	out, pi, err := executeGuestPublicInputs(c.binaryFile, inputs, job.Type, c.gogen)
	if err != nil {
		return failResult(job.ID, err)
	}
	vk := devProgramVK(job.GuestProgramID)
	proofBytes, err := devmodeProof(job.Type, executedPublicInputs(out[:guestOutputHashSize], vk), c.cfg.GnarkAssets)
	if err != nil {
		return failResult(job.ID, err)
	}

	return Result{
		JobID:                   job.ID,
		Status:                  ResultStatusOK,
		ProofBytes:              proofBytes,
		AggregationPublicInputs: pi,
		GuestOutput:             out,
		ProgramVK:               field.OctupletToBytes(vk),
	}
}

// proveDevPartial runs the guest, checks its trace against the constraints, and
// returns its output, as dev-zkvm does, with a devmode proof of the output hash
// in place of a real proof. Payload is the guest input, as in dev-zkvm.
func (c *Core) proveDevPartial(ctx context.Context, job Job) Result {
	g, err := c.loadGuest(job.GuestProgramID)
	if err != nil {
		return failResult(job.ID, err)
	}
	inputs, err := c.encodeGuestInputs(job, g)
	if err != nil {
		return failResult(job.ID, fmt.Errorf("building inputs: %w", err))
	}

	// The lazy trace keeps no output, so Execute gives it. It also fails fast
	// on a rejected block, before the trace.
	out, pi, err := executeGuestPublicInputs(c.driver.BinaryFile, inputs, job.Type, c.gogen)
	if err != nil {
		return failResult(job.ID, err)
	}

	target, err := job.Type.Target()
	if err != nil {
		return failResult(job.ID, err)
	}

	// Every shard, so that the result is the root.
	root, _, err := c.runProve(ctx, &zkcdriver.PreReadInputs{Inputs: inputs}, nil, target)
	if err != nil {
		return failResult(job.ID, err)
	}
	vk := devProgramVK(job.GuestProgramID)
	pub, err := c.devmodePublicInputs(root.Pub, out[:guestOutputHashSize], vk)
	if err != nil {
		return failResult(job.ID, err)
	}
	proofBytes, err := devmodeProof(job.Type, pub, c.cfg.GnarkAssets, c.profile.Roots[targets.Zig]...)

	if err != nil {
		return failResult(job.ID, err)
	}

	return Result{
		JobID:                   job.ID,
		Status:                  ResultStatusOK,
		ProofBytes:              proofBytes,
		AggregationPublicInputs: pi,
		GuestOutput:             out,
		ProgramVK:               field.OctupletToBytes(vk),
	}

}

// checkAssignment proves the assignment, which commits to nothing and checks
// the evaluations left, then verifies the proof, which runs the compiled
// checks: the quotients, the lookups and the message bus. It returns the proof
// and its public inputs.
func (c *Core) checkAssignment(assign func(*wiop.Runtime)) (proof wiop.Proof, pub wiop.PublicInput, err error) {
	// A failed query check panics.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("checking the trace: %v", r)
		}
	}()
	proof, pub = c.sys.Prove(assign, wiop.ProveOptions{CheckUnreducedQueries: true})
	if err := c.sys.Verify(proof, pub); err != nil {
		return wiop.Proof{}, nil, fmt.Errorf("checking the trace: %w", err)
	}
	return proof, pub, nil
}

// devmodePublicInputs returns the public inputs of the devmode proof from those
// of the trace: the guest output hash, which must be hash, then the dev
// program VK vk, as the trace commits nothing.
func (c *Core) devmodePublicInputs(pub wiop.PublicInput, hash []byte, vk field.Octuplet) (wiop.PublicInput, error) {
	out := make(wiop.PublicInput, 0, devmode.NumPublicInputs)
	for i, b := range hash {
		var e field.Element
		e.SetUint64(uint64(b))
		_, pos := c.sys.LookupPublicInputByTag(risc5.GuestPublicOutputsPI, i)
		if diff := pub[pos].Sub(field.ElemFromBase(e)); !diff.IsZero() {
			return nil, fmt.Errorf("traced guest output byte %d is %v, the executed one %d", i, pub[pos], b)
		}
		out = append(out, pub[pos])
	}
	for _, limb := range vk {
		out = append(out, field.ElemFromBase(limb))
	}
	return out, nil
}

// executedPublicInputs returns the public inputs of the devmode proof of a run
// with no trace: the guest output hash, then the dev program VK vk.
func executedPublicInputs(hash []byte, vk field.Octuplet) wiop.PublicInput {
	out := make(wiop.PublicInput, 0, devmode.NumPublicInputs)
	for _, b := range hash {
		var e field.Element
		e.SetUint64(uint64(b))
		out = append(out, field.ElemFromBase(e))
	}
	for _, limb := range vk {
		out = append(out, field.ElemFromBase(limb))
	}
	return out
}

// devProgramVK returns the program VK of the devmode proofs, which commit
// nothing: the guest's Program ID, each 4-byte big-endian limb reduced into the
// field. Unlike a real VK it is not bound to the program, but it differs per
// guest, so L1 can allowlist it as it does a real one.
func devProgramVK(programID [32]byte) field.Octuplet {
	var vk field.Octuplet
	for i := range vk {
		vk[i].SetUint64(uint64(binary.BigEndian.Uint32(programID[4*i:])))
	}
	return vk
}

// devmodeProof returns a devmode proof of pub for a job of type t. An
// aggregation proof is read by L1, so it is a gnark (BN254 PLONK) proof in the
// layout of the gnark Solidity verifier. The other proofs are read by the
// guests, so they are the image of a wiop devmode proof, for the guest base.
func devmodeProof(t ProofType, pub wiop.PublicInput, loaded *GnarkAssets, pcsOpts ...pcs.Option) ([]byte, error) {
	target, err := t.Target()
	if err != nil {
		return nil, err
	}
	if target == targets.Gnark {
		var (
			proof plonk.Proof
			err   error
		)
		if loaded != nil {
			proof, err = devmode.GnarkProveWithKeys(loaded.CCS, loaded.PK, pub)
		} else {
			proof, err = devmode.GnarkProve(pub)
		}
		if err != nil {
			return nil, err
		}
		return devmode.GnarkEncode(proof)
	}
	var opts []compilers.Option
	if len(pcsOpts) > 0 {
		opts = []compilers.Option{compilers.ConfigurePCS(pcsOpts...)}
	}
	sys, err := devmode.NewSystem(opts...)
	if err != nil {
		return nil, fmt.Errorf("building the devmode system: %w", err)
	}
	proof, pub, err := devmode.Prove(sys, pub)
	if err != nil {
		return nil, err
	}
	img, err := devmode.Encode(sys, proof, pub, devmode.GuestBase)
	if err != nil {
		return nil, fmt.Errorf("encoding the devmode proof: %w", err)
	}
	return img, nil
}

// programVK returns the program VK in the public inputs pub of a proof over the
// trace system, in the response layout of [Result.ProgramVK].
func (c *Core) programVK(pub wiop.PublicInput) [32]byte {
	return field.OctupletToBytes(risc5.GetProgramVK(c.sys, pub))
}

// executeGuest runs the guest under zkc Execute (the no-trace path), with gogen
// when gogen is non-nil or the interpreter otherwise, and returns its validated
// output, framed with schema.
func executeGuest(
	binf *zkcdriver.BinaryFile, inputs map[string]bit.Array, schema uint16, gogen *vm.GoGenManager,
) (bit.Array, error) {
	cfg := vm.DEFAULT_EXECUTION_CONFIG
	if gogen != nil {
		cfg = cfg.WithGoGen(util.Some(gogen))
	}
	output, errs := binf.Execute(inputs, cfg)
	return classifyGuestOutput(output, errs, schema)
}

// executeGuestPublicInputs runs the guest under zkc Execute and returns its
// output (hash || frame) and, for an aggregation job, its public inputs.
func executeGuestPublicInputs(
	binf *zkcdriver.BinaryFile, inputs map[string]bit.Array, t ProofType, gogen *vm.GoGenManager,
) (out []byte, pi AggregationPublicInputs, err error) {
	schema, err := outputSchemaID(t)
	if err != nil {
		return nil, pi, err
	}
	guestOutput, err := executeGuest(binf, inputs, schema, gogen)
	if err != nil {
		return nil, pi, err
	}
	out = guestOutput.Bytes()
	if schema == aggregationOutputSchemaID {
		if pi, err = decodeAggregationPublicInputs(out[guestOutputHashSize:]); err != nil {
			return nil, pi, fmt.Errorf("decoding the guest public inputs: %w", err)
		}
	}
	return out, pi, nil
}

// classifyGuestOutput turns a ZkC Execute result into either the guest's
// validated output, framed with schema, or an error that distinguishes a guest
// block rejection (a recognized [vm.Failure], the guest's own exit on an
// invalid block) from an internal VM failure (a prover-side bug). A guest that
// rejects the block writes no output, so a missing guest_output is also a
// rejection. The guest_output must be exactly the hash, the only bytes the
// proof binds, and the guest_log the schema id and public inputs it commits to.
func classifyGuestOutput(output map[string]bit.Array, errs []error, schema uint16) (res bit.Array, err error) {
	if len(errs) > 0 {
		return res, guestError(errors.Join(errs...))
	}

	out, ok := output[guestOutputMemory]
	if !ok {
		return res, fmt.Errorf("guest wrote no %s output (block likely invalid)", guestOutputMemory)
	}
	if n := len(out.Bytes()); n != guestOutputHashSize {
		return res, fmt.Errorf("guest wrote %d bytes to %s, want the %d-byte hash", n, guestOutputMemory, guestOutputHashSize)
	}
	log, ok := output[guestLogMemory]
	if !ok {
		return res, fmt.Errorf("guest wrote the hash but no %s (schema id and public inputs)", guestLogMemory)
	}
	if err = checkGuestOutputFrame(out.Bytes(), log.Bytes(), schema); err != nil {
		return res, fmt.Errorf("%s does not follow the spec: %w", guestOutputMemory, err)
	}
	frame := slices.Concat(out.Bytes(), log.Bytes())
	return bit.NewArray(frame, uint(len(frame)*8), bit.BigEndian), nil
}

// guestError distinguishes a guest block rejection (a recognized [vm.Failure],
// the guest's own exit on an invalid block) from an internal VM failure (a
// prover-side bug) in the errors of a ZkC execution or tracing.
func guestError(err error) error {
	var failure *vm.Failure
	if errors.As(err, &failure) {
		return fmt.Errorf("guest rejected the block (invalid): %s", failure.Message)
	}
	return fmt.Errorf("guest VM execution failed: %w", err)
}

// checkGuestOutputFrame checks the spec frame of the guest output: framed is
// schema || public inputs and hash commits to it. The commitment is
// keccak256(framed), except for the aggregation schema, where it is the L1
// public-input hash of the decoded public inputs. The public inputs are bound
// by the hash, which dev-partial checks against the trace.
func checkGuestOutputFrame(hash, framed []byte, schema uint16) error {
	if len(framed) < guestOutputSchemaIDSize {
		return fmt.Errorf("%d bytes after the hash, shorter than the schema id", len(framed))
	}
	if got := binary.BigEndian.Uint16(framed); got != schema {
		return fmt.Errorf("schema id is 0x%04x, want 0x%04x", got, schema)
	}
	if schema == aggregationOutputSchemaID {
		pi, err := decodeAggregationPublicInputs(framed)
		if err != nil {
			return fmt.Errorf("decoding the public inputs: %w", err)
		}
		if !bytes.Equal(hash, aggregationPublicInputHash(pi)) {
			return errors.New("hash does not match the L1 public-input hash of the public inputs")
		}
		return nil
	}
	if !bytes.Equal(hash, keccak256(framed)) {
		return errors.New("hash does not match keccak256(schema id || public inputs)")
	}
	return nil
}

// GuestOutputPublicInputs returns the SSZ public inputs of guest output out
// (hash || schema id || public inputs), after it checks the hash and that the
// schema id is the output schema of proof type t.
func GuestOutputPublicInputs(out []byte, t ProofType) ([]byte, error) {
	schema, err := outputSchemaID(t)
	if err != nil {
		return nil, err
	}
	if len(out) < guestOutputHashSize {
		return nil, fmt.Errorf("guest output is %d bytes, shorter than the hash", len(out))
	}
	hash, framed := out[:guestOutputHashSize], out[guestOutputHashSize:]
	if err := checkGuestOutputFrame(hash, framed, schema); err != nil {
		return nil, err
	}
	return framed[guestOutputSchemaIDSize:], nil
}

func keccak256(b []byte) []byte {
	h := sha3.NewLegacyKeccak256()
	h.Write(b)
	return h.Sum(nil)
}

// proveFull is the real proving path; it is blocked at SerializeProof today.
func (c *Core) proveFull(ctx context.Context, job Job) Result {
	g, err := c.loadGuest(job.GuestProgramID)
	if err != nil {
		return failResult(job.ID, err)
	}
	target, err := job.Type.Target()
	if err != nil {
		return failResult(job.ID, err)
	}
	if target == targets.Gnark && len(job.ShardIndexes) == 0 && c.cfg.GnarkAssets == nil {
		return failResult(job.ID, fmt.Errorf("full %s proving requires loaded gnark assets (configure assets_dir)", job.Type))
	}
	inputs, err := c.buildInputs(job, g)
	if err != nil {
		return failResult(job.ID, fmt.Errorf("building inputs: %w", err))
	}

	node, numShards, err := c.runProve(ctx, &zkcdriver.PreReadInputs{Inputs: inputs}, job.ShardIndexes, target)
	if err != nil {
		return failResult(job.ID, err)
	}
	// A strict subset of the shards is a conglomeration node for the
	// orchestrator to merge further, never a final proof.
	if uint(len(node.Coverage)) != numShards {
		return Result{JobID: job.ID, Status: ResultStatusNode, Node: &node, NumShards: numShards}
	}
	if target == targets.Gnark {
		proofBytes, programVK, err := c.wrapGnarkRoot(node.Proof, node.Pub)
		if err != nil {
			return failResult(job.ID, fmt.Errorf("wrapping gnark proof: %w", err))
		}
		return Result{
			JobID:      job.ID,
			Status:     ResultStatusOK,
			ProofBytes: proofBytes,
			ProgramVK:  programVK,
		}
	}
	//nolint (until SerializeProof implemented)
	proofBytes, err := SerializeProof(node.Proof, node.Pub)
	//nolint (whilst SerializeProof unimplemented)
	if err != nil {
		return failResult(job.ID, fmt.Errorf("serializing proof: %w", err))
	}

	return Result{
		JobID:      job.ID,
		Status:     ResultStatusOK,
		ProofBytes: proofBytes,
		ProgramVK:  c.programVK(node.Pub),
	}
}

// wrapGnarkRoot wraps a finalized gnark-target root proof in BN254 PLONK using
// pre-loaded .ccs and .pk (without compiling the gnark circuit) and verifies
// the proof against the key's VK before encoding it for Solidity.
func (c *Core) wrapGnarkRoot(proof wiop.Proof, pub wiop.PublicInput) ([]byte, [32]byte, error) {
	if c.cfg.GnarkAssets == nil {
		return nil, [32]byte{}, fmt.Errorf("loaded gnark assets required (configure assets_dir)")
	}
	root, err := c.rootFor(targets.Gnark)
	if err != nil {
		return nil, [32]byte{}, err
	}
	rr, ok := root.(*conglomeration.RecursionRoot)
	if !ok {
		return nil, [32]byte{}, fmt.Errorf("gnark root has unexpected type %T", root)
	}
	rootSys := rr.System()
	w := gnark.NewWrapper(rootSys, c.cfg.GnarkAssets.CCS, c.cfg.GnarkAssets.PK)
	plonkProof, err := w.Prove(proof, pub)
	if err != nil {
		return nil, [32]byte{}, err
	}
	encoded, err := gnark.EncodeSolidity(plonkProof)
	if err != nil {
		return nil, [32]byte{}, err
	}
	return encoded, field.OctupletToBytes(risc5.GetProgramVK(rootSys, pub)), nil
}

// buildInputs converts a Job's Payload into the guest and memory inputs ZkC
// expects for guest g.
func (c *Core) buildInputs(job Job, g guestProgram) (map[string]bit.Array, error) {
	if err := sanityCheckJobs(job, c.profile.Sharded()); err != nil {
		return nil, err
	}
	return c.encodeGuestInputs(job, g)
}

// encodeGuestInputs converts a Job's Payload into the guest and memory inputs
// ZkC expects, without the proving-path single-block check. dev-zkvm passes the
// whole extended (0x0002) input and lets the guest conflate the range.
func (c *Core) encodeGuestInputs(job Job, g guestProgram) (map[string]bit.Array, error) {
	dataBlobs, err := predecoding.NewData(
		predecoding.DefaultInputOrigin,
		decodePayload(job),
		predecoding.WithLengthPrefix(),
	)
	if err != nil {
		return nil, fmt.Errorf("building data section: %w", err)
	}
	inputs, err := predecoding.EncodeInputs(g.program, dataBlobs)
	if err != nil {
		return nil, err
	}
	maps.Copy(inputs, g.decoded.EncodeInputs())
	return inputs, nil
}

func sanityCheckJobs(job Job, sharded bool) error {
	if _, err := checkShardIndexes(job.ShardIndexes, sharded); err != nil {
		return fmt.Errorf("shard indexes: %w", err)
	}

	// Inverted ranges are malformed input.
	if job.EndBlock < job.StartBlock {
		return fmt.Errorf("invalid block range [%d, %d]: EndBlock < StartBlock",
			job.StartBlock, job.EndBlock)
	}

	// Multi-block guest-input conflation is not implemented yet.
	if job.EndBlock > job.StartBlock {
		return fmt.Errorf("multi-block job [%d, %d]: %w",
			job.StartBlock, job.EndBlock, ErrNotImplemented)
	}

	return nil
}

// runProve lazily traces the inputs, proves and verifies the shards of
// shardIndexes (all of them if empty) [Config.ShardWorkers] at a time, so that
// only those shards are materialised at any moment rather than the whole
// trace, and conglomerates the shard proofs as they arrive. It returns the
// resulting node and the trace's shard count; the node is the root finalized
// for target, and has passed the root checks, iff it covers every shard. In
// full mode sharding is always enabled, so even a single-shard trace goes
// through the merger and target root.
func (c *Core) runProve(
	ctx context.Context,
	preRead *zkcdriver.PreReadInputs,
	shardIndexes []uint,
	target targets.Target,
) (conglomeration.Node, uint, error) {

	// With sharding, this only runs the fast-mode pass recording one checkpoint
	// per shard.
	lazyTrace, err := c.driver.TryTraceZkcInputs(preRead)
	if err != nil {
		return conglomeration.Node{}, 0, fmt.Errorf("tracing: %w", guestError(err))
	}
	numShards := lazyTrace.Len()
	indexes := slices.Sorted(slices.Values(shardIndexes))
	if len(indexes) == 0 {
		indexes = make([]uint, numShards)
		for i := range indexes {
			indexes[i] = uint(i)
		}
	}
	if len(indexes) == 0 {
		return conglomeration.Node{}, 0, errors.New("the trace has no shards")
	}
	if last := indexes[len(indexes)-1]; last >= numShards {
		return conglomeration.Node{}, 0, fmt.Errorf("shard index %d out of range, the trace has %d shards", last, numShards)
	}

	// With sharding the in-shard message-bus check is off, so even a single
	// shard needs the root checks of the merger.
	sharded := c.profile.Sharded()
	isRoot := len(indexes) == int(numShards)
	needsMerger := len(indexes) > 1 || (isRoot && sharded)
	if !isRoot {
		logrus.Infof("Proving %d of %d shards: the result is a conglomeration node, not a final proof", len(indexes), numShards)
	}

	// Without a merger there is a single shard, whose proof is the result as
	// is: no reducer, which would lift it through the merger.
	if !needsMerger {
		node, err := c.proveOneShard(ctx, lazyTrace, indexes[0])
		if err != nil {
			return conglomeration.Node{}, 0, err
		}
		return node, numShards, nil
	}

	var rootFinalizer conglomeration.Finalizer
	if isRoot && sharded {
		rootFinalizer, err = c.rootFor(target)
		if err != nil {
			return conglomeration.Node{}, 0, err
		}
	}
	merger, err := c.ensureMerger()
	if err != nil {
		return conglomeration.Node{}, 0, err
	}
	logrus.Infof("Conglomerating %d of %d shards with %T", len(indexes), numShards, merger)

	reducer := conglomeration.NewReducer(merger, conglomeration.DefaultMaxInFlightMerges)
	if err := c.proveShards(ctx, lazyTrace, indexes, reducer); err != nil {
		return conglomeration.Node{}, 0, err
	}
	// The last merge is the root merge when every shard is covered.
	var last func([]conglomeration.Node) (conglomeration.Node, error)
	if rootFinalizer != nil {
		last = func(children []conglomeration.Node) (conglomeration.Node, error) {
			return rootFinalizer.Finalize(children, numShards)
		}
	}
	root, err := reducer.Close(last)
	if err != nil {
		return conglomeration.Node{}, 0, fmt.Errorf("merging: %w", err)
	}
	return root, numShards, nil
}

// shardSizeHint says what to change when shard i does not fit in a column. A
// smaller shard size in the profile does not shrink every module: blobs_data
// follows the block input, and most of ram in shard 0 is there whatever the
// input (LFDT-Lineth/zkc#2346).
func (c *Core) shardSizeHint(i uint) string {
	switch {
	case !c.profile.Sharded():
		return "the profile has sharding disabled"
	case i == 0:
		return "reduce the profile shard size; it does not help for ram in shard 0 or for blobs_data, " +
			"which do not follow shard size"
	default:
		return "reduce the profile shard size; it does not help for blobs_data, which follows the block input"
	}
}

// proveShards traces and proves the shards of indexes, [Config.ShardWorkers]
// at a time, and gives each to reducer when it is done. The first error
// cancels the other shards and is returned.
func (c *Core) proveShards(
	ctx context.Context, lazyTrace zkcdriver.LazyTrace, indexes []uint, reducer *conglomeration.Reducer,
) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("before shard %d: %w", indexes[0], err)
	}
	// shards runs each shard in a goroutine, at most ShardWorkers at a time.
	// Its ctx is cancelled at the first error, which shards.Wait returns.
	shards, ctx := errgroup.WithContext(ctx)
	shards.SetLimit(max(c.cfg.ShardWorkers, 1))
	var done atomic.Int64
	for _, i := range indexes {
		shards.Go(func() error {
			start := time.Now()
			node, err := c.proveOneShard(ctx, lazyTrace, i)
			if err != nil {
				return err
			}
			// The job failed or was cancelled meanwhile: nobody needs the merge,
			// and the error makes sure the job does not succeed without this shard.
			if err := ctx.Err(); err != nil {
				return fmt.Errorf("after shard %d: %w", i, err)
			}
			// Add reports a merge that failed meanwhile: stop rather than
			// prove shards whose result is already lost.
			if err := reducer.Add(node); err != nil {
				return fmt.Errorf("merging after shard %d: %w", i, err)
			}
			logrus.Infof("Shard %d done in %s: %d of %d",
				i, time.Since(start).Round(100*time.Millisecond), done.Add(1), len(indexes))
			return nil
		})
	}
	return shards.Wait()
}

// proveOneShard traces and proves the ith shard of the lazy trace.
func (c *Core) proveOneShard(ctx context.Context, lazyTrace zkcdriver.LazyTrace, i uint) (conglomeration.Node, error) {
	if err := ctx.Err(); err != nil {
		return conglomeration.Node{}, fmt.Errorf("before shard %d: %w", i, err)
	}
	shard, err := traceShard(lazyTrace, i)
	if err != nil {
		return conglomeration.Node{}, err
	}
	// Assigning a module over the limit would panic in a worker goroutine,
	// which no recover here can catch.
	if err := c.driver.CheckShardFits(shard, wiop.ColumnSizeMaxSupported); err != nil {
		return conglomeration.Node{}, fmt.Errorf("shard %d does not fit in a column (%s): %w",
			i, c.shardSizeHint(i), err)
	}
	proof, pub, err := c.proveShard(shard)
	if err != nil {
		return conglomeration.Node{}, fmt.Errorf("shard %d: %w", i, err)
	}
	return conglomeration.Node{Coverage: []uint{i}, Proof: proof, Pub: pub}, nil
}

// traceShard traces and expands the ith shard of the lazy trace.
func traceShard(lazyTrace zkcdriver.LazyTrace, i uint) (zkcdriver.Shard, error) {
	shard, errs := lazyTrace.Get(i)
	if len(errs) > 0 {
		return zkcdriver.Shard{}, fmt.Errorf("tracing shard %d: %w", i, errors.Join(errs...))
	}
	if shard.IsEmpty() {
		return zkcdriver.Shard{}, fmt.Errorf("tracing shard %d: no shard produced", i)
	}
	return shard.Unwrap(), nil
}

// proveShard proves the given shard, then verifies the proof. In dev-partial it
// checks the shard instead.
func (c *Core) proveShard(shard zkcdriver.Shard) (wiop.Proof, wiop.PublicInput, error) {
	assign := func(rt *wiop.Runtime) { c.driver.AssignTraceShard(rt, shard, field.Octuplet{}) }
	if c.mode == ProverModeDevPartial {
		return c.checkAssignment(assign)
	}
	proof, pub := c.sys.Prove(assign)
	// Verify proof
	if err := c.sys.Verify(proof, pub); err != nil {
		return wiop.Proof{}, nil, fmt.Errorf("proof verification: %w", err)
	}
	return proof, pub, nil
}

// SerializeProof encodes a wiop.Proof into the wire bytes the coordinator
// expects in the "proof" field of the response.
//
// Wire format not yet decided.
// nolint
func SerializeProof(_ wiop.Proof, _ wiop.PublicInput) ([]byte, error) {
	return nil, fmt.Errorf("SerializeProof: %w", ErrNotImplemented)
}

// decodePayload extracts the guest input bytes from a Job's Payload.
// Today it is a pass-through; request adapters already do protocol-specific
// encoding before constructing Jobs.
func decodePayload(job Job) []byte {
	return job.Payload
}

func failResult(jobID string, err error) Result {
	return Result{JobID: jobID, Status: ResultStatusFailed, Err: err}
}
