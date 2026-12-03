package backend

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"sync/atomic"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/elfmapping"
	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/predecoding"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/guests"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/conglomeration"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/conglomeration/gnarkwrap"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/messagebus"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/proofserialization"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/LFDT-Lineth/zkc/pkg/util/collection/bit"
	"github.com/LFDT-Lineth/zkc/pkg/zkc/vm"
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

// TargetOf returns the target verifier of the proofs of type t: verifier-ray,
// run by the guest of the next layer, or the gnark wrapper circuit for L1.
func TargetOf(t ProofType) (conglomeration.Target, error) {
	switch t {
	case ProofTypeL2Execution, ProofTypeRollup:
		return conglomeration.TargetZig, nil
	case ProofTypeRollupAggregation:
		return conglomeration.TargetGnark, nil
	}
	return "", fmt.Errorf("no target verifier for proof type %q: %w", t, ErrNotImplemented)
}

// Core is the shared proving kernel. Initialize once via [New]; it is
// safe for concurrent use after that; each [Prove] call gets its own
// wiop.Runtime.
type Core struct {
	cfg    Config
	mode   ProverMode
	sys    *wiop.System
	driver *zkcdriver.ZkCDriver
	guests guests.Store

	// merger runs the merges of the conglomeration tree over the shard
	// proofs, roots its root merge for each target verifier. In full they are
	// those of tree, which is nil without sharding; dev-partial uses
	// [conglomeration.MockMerger] for all.
	merger conglomeration.Merger
	roots  map[conglomeration.Target]conglomeration.Finalizer
	tree   *conglomeration.Tree
	// wrapper makes the proof of an aggregation job from its root proof. nil
	// in full without [Config.AssetsDir].
	wrapper rootWrapper

	// binaryFile is the compiled R5 arithmetization, used by dev-zkvm to run the
	// guest under ZkC Execute (the no-trace path). nil outside dev-zkvm.
	binaryFile *zkcdriver.BinaryFile
}

// guestProgram is a guest ELF mapped and predecoded for ZkC.
type guestProgram struct {
	program elfmapping.Program
	decoded predecoding.DecodedProgram
}

// parseGuest maps and predecodes a guest ELF.
func parseGuest(elf []byte) (guestProgram, error) {
	program, err := elfmapping.Load(bytes.NewReader(elf))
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

// New loads the circuit binary, calls [zkcdriver.NewZkCDriver] to define all
// columns and constraints, and returns a [Core] ready to prove. The guest ELF is
// loaded per job, from [Job.GuestProgramID].
func New(cfg Config) (*Core, error) {
	mode := cfg.Mode
	if mode == "" {
		mode = ProverModeFull
	}
	if !mode.Valid() {
		return nil, fmt.Errorf("invalid prover mode %q", cfg.Mode)
	}
	// dev-mock runs no guest, so it loads no circuit bin or guest ELF.
	if !mode.needsArtifacts() {
		return &Core{cfg: cfg, mode: mode}, nil
	}
	if cfg.GuestsDir == "" {
		return nil, fmt.Errorf("guests folder must be set for prover mode %q", mode)
	}

	// dev-zkvm runs the guest under ZkC Execute (no trace, no AIR), so it needs
	// the compiled arithmetization and the guest ELF but not the wiop system,
	// driver, or public-output columns the proving modes build.
	if mode == ProverModeDevZkVM {
		return newDevZkVM(cfg, mode)
	}
	if mode == ProverModeDevPartial {
		return newDevPartial(cfg, mode)
	}

	return newFull(cfg, mode, conglomeration.ProductionProfile())
}

// newFull builds a Core that proves the trace: the R5 arithmetization and its
// public inputs, compiled with the PCS of p and, with sharding, the
// conglomeration tree over it, with the root of each target of
// [Config.Targets].
func newFull(cfg Config, mode ProverMode, p conglomeration.Profile) (*Core, error) {
	bin, err := circuitBin(cfg.CircuitBinPath)
	if err != nil {
		return nil, err
	}

	sys := wiop.NewSystemf(wiopSystemName)
	sys.NewRound()

	// round 0 is reserved for the idential data, variable data per shard goes to round 1
	driver := zkcdriver.NewZkCDriver(sys, zkcdriver.Settings{TraceRound: 1, ShardSize: cfg.ShardSize}, bytes.NewReader(bin))

	// Must run after the arithmetization is defined, so the guest_output columns
	// and the program round exist, and before the compiler passes, which
	// discharge the guest-output openings and commit the program round that the
	// program VK cells read.
	risc5.RegisterPublicInputs(sys)

	// Shared randomness is off: no preflight computes γ yet. Unsound: the bus
	// coins then depend on round 0 only, not on the trace.
	opts := append([]compilers.Option{compilers.ConfigureMessageBus(messagebus.WithoutSharedRandomness())}, p.Shard...)
	if err := compilers.CompileFull(sys, opts...); err != nil {
		return nil, fmt.Errorf("compiling the wiop system: %w", err)
	}

	risc5.CheckPublicInputs(sys)

	c := &Core{
		cfg:    cfg,
		mode:   mode,
		sys:    sys,
		driver: driver,
		guests: guests.Store{Dir: cfg.GuestsDir},
	}
	if mode == ProverModeDevFullDummyWrap {
		c.wrapper = dummyWrapper{}
	}
	// Without sharding the single shard's proof is the result: no tree.
	if cfg.ShardSize == 0 {
		return c, nil
	}
	targets := cfg.Targets
	if len(targets) == 0 {
		targets = []conglomeration.Target{conglomeration.TargetZig, conglomeration.TargetGnark}
	}
	if c.tree, err = conglomeration.NewTree(sys, p, targets...); err != nil {
		return nil, fmt.Errorf("compiling the conglomeration tree: %w", err)
	}
	c.merger = c.tree.Merger
	c.roots = map[conglomeration.Target]conglomeration.Finalizer{}
	for target, root := range c.tree.Roots {
		c.roots[target] = root
	}
	if mode == ProverModeFull && cfg.AssetsDir != "" && c.tree.Roots[conglomeration.TargetGnark] != nil {
		w, err := c.tree.LoadGnarkWrapper(cfg.AssetsDir)
		if err != nil {
			return nil, err
		}
		c.wrapper = gnarkWrapper{w}
	}
	return c, nil
}

// circuitBin returns the compiled R5 arithmetization: the file at path, or
// the embedded one when path is empty.
func circuitBin(path string) ([]byte, error) {
	if path != "" {
		bin, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("opening circuit bin %q: %w", path, err)
		}
		return bin, nil
	}
	binf, err := embedded.CompiledBinaryFile()
	if err != nil {
		return nil, fmt.Errorf("compiling R5 arithmetization: %w", err)
	}
	bin, err := binf.MarshalBinary()
	if err != nil {
		return nil, fmt.Errorf("encoding R5 arithmetization: %w", err)
	}
	return bin, nil
}

// checkShardIndexes returns a sorted copy of the shard indexes, rejecting
// duplicates and, without sharding (shardSize zero), any shard other than 0.
func checkShardIndexes(indexes []uint, shardSize uint64) ([]uint, error) {
	indexes = slices.Sorted(slices.Values(indexes))
	for k, i := range indexes {
		if k > 0 && indexes[k-1] == i {
			return nil, fmt.Errorf("duplicate shard index %d", i)
		}
		if shardSize == 0 && i != 0 {
			return nil, fmt.Errorf("shard index %d requires a non-zero shard size", i)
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
	}, nil
}

// newDevPartial builds a Core that checks the trace: the R5 arithmetization and
// its public inputs, compiled as in full but without a PCS, so that proving a
// trace commits to nothing and checks it against every constraint. Its proofs
// are devmode proofs.
func newDevPartial(cfg Config, mode ProverMode) (*Core, error) {
	binf, err := embedded.CompiledBinaryFile()
	if err != nil {
		return nil, fmt.Errorf("compiling R5 arithmetization: %w", err)
	}
	bin, err := binf.MarshalBinary()
	if err != nil {
		return nil, fmt.Errorf("encoding R5 arithmetization: %w", err)
	}

	sys := wiop.NewSystemf(wiopSystemName)
	sys.NewRound()
	if cfg.ShardSize == 0 {
		logrus.Warnf("dev-partial without shard_size: a real block does not fit in one shard")
	}
	settings := zkcdriver.Settings{TraceRound: 1, ShardSize: cfg.ShardSize}
	driver := zkcdriver.NewZkCDriver(sys, settings, bytes.NewReader(bin))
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

	// Without sharding the single shard checks its own message bus; with it,
	// the mock merger checks the bus across the shards.
	mock := conglomeration.NewMockMerger(sys)
	return &Core{
		cfg:    cfg,
		mode:   mode,
		sys:    sys,
		driver: driver,
		guests: guests.Store{Dir: cfg.GuestsDir},
		merger: mock,
		roots: map[conglomeration.Target]conglomeration.Finalizer{
			conglomeration.TargetZig: mock, conglomeration.TargetGnark: mock,
		},
	}, nil
}

// Prove runs a single [Job] and returns its [Result]. Each mode is dispatched
// here; modes that cannot run yet return their blocker error.
func (c *Core) Prove(ctx context.Context, job Job) Result {
	switch c.mode {
	case ProverModeDevMock:
		return c.proveDevMock(job)
	case ProverModeDevZkVM:
		return c.proveDevZkVM(job)
	case ProverModeDevPartial:
		return c.proveDevPartial(ctx, job)
	case ProverModeFull, ProverModeDevFullDummyWrap:
		return c.proveFull(ctx, job)
	default:
		return failResult(job.ID, fmt.Errorf("unknown prover mode %q: %w", c.mode, ErrNotImplemented))
	}
}

// proveDevMock returns a placeholder result: success, a marker proof, and zero
// public inputs except EndBlockNumber, which the coordinator needs to identify
// the proven batch. It runs no guest and ignores Payload.
func (c *Core) proveDevMock(job Job) Result {
	result := Result{
		JobID:        job.ID,
		Status:       ResultStatusOK,
		ProofBytes:   DevMarkerProof(ProverModeDevMock),
		PublicInputs: PublicInputs{EndBlockNumber: job.EndBlock},
	}
	switch job.Type {
	case ProofTypeRollup:
		result.RollupPublicInputs.EndBlockNumber = job.EndBlock
	case ProofTypeRollupAggregation:
		result.AggregationPublicInputs.EndBlockNumber = job.EndBlock
	}
	return result
}

// proveDevZkVM runs the guest under ZkC Execute and returns the public inputs
// decoded from its output, the output itself for the runner's native runner
// check, and a devmode proof of the output hash, the same proof format as
// dev-partial but with no trace check. Payload is the guest input: the
// extended (0x0002) input, the same bytes the native runner consumes, or the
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

	out, pi, err := executeGuestPublicInputs(c.binaryFile, inputs, job.Type, c.cfg.GoGen)
	if err != nil {
		return failResult(job.ID, err)
	}
	proofBytes, err := devmodeProof(job.Type, executedPublicInputs(out[:guestOutputHashSize]))
	if err != nil {
		return failResult(job.ID, err)
	}

	return Result{
		JobID:                   job.ID,
		Status:                  ResultStatusOK,
		ProofBytes:              proofBytes,
		PublicInputs:            pi.execution,
		RollupPublicInputs:      pi.rollup,
		AggregationPublicInputs: pi.aggregation,
		GuestOutput:             out,
	}
}

// proveDevPartial runs the guest, checks its trace against the constraints, and
// returns the public inputs decoded from its output, with a devmode proof of
// the output hash in place of a real proof. Payload is the guest input, as in
// dev-zkvm.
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
	out, pi, err := executeGuestPublicInputs(c.driver.BinaryFile, inputs, job.Type, c.cfg.GoGen)
	if err != nil {
		return failResult(job.ID, err)
	}

	// Every shard, so that the result is the root.
	root, _, err := c.runProve(ctx, &zkcdriver.PreReadInputs{Inputs: inputs}, nil, job.Type)
	if err != nil {
		return failResult(job.ID, err)
	}
	pub, err := c.devmodePublicInputs(root.Pub, out[:guestOutputHashSize])
	if err != nil {
		return failResult(job.ID, err)
	}
	proofBytes, err := devmodeProof(job.Type, pub)
	if err != nil {
		return failResult(job.ID, err)
	}

	return Result{
		JobID:                   job.ID,
		Status:                  ResultStatusOK,
		ProofBytes:              proofBytes,
		PublicInputs:            pi.execution,
		RollupPublicInputs:      pi.rollup,
		AggregationPublicInputs: pi.aggregation,
		GuestOutput:             out,
		ProgramVK:               c.programVK(root.Pub),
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
// of the trace: the guest output hash, which must be hash, then the program
// VK, zero as nothing is committed.
func (c *Core) devmodePublicInputs(pub wiop.PublicInput, hash []byte) (wiop.PublicInput, error) {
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
	for i := range risc5.NumProgramVK {
		_, pos := c.sys.LookupPublicInputByTag(risc5.ProgramVKPI, i)
		out = append(out, pub[pos])
	}
	return out, nil
}

// executedPublicInputs returns the public inputs of the devmode proof of a run
// with no trace: the guest output hash, then a zero program VK.
func executedPublicInputs(hash []byte) wiop.PublicInput {
	out := make(wiop.PublicInput, devmode.NumPublicInputs)
	for i := range out {
		var e field.Element
		if i < len(hash) {
			e.SetUint64(uint64(hash[i]))
		}
		out[i] = field.ElemFromBase(e)
	}
	return out
}

// devmodeProof returns a devmode proof of pub for a job of type t. An
// aggregation proof is read by L1, so it is a gnark (BN254 PLONK) proof in the
// layout of the gnark Solidity verifier. The other proofs are read by the
// guests, so they are the image of a wiop devmode proof, for the guest base.
func devmodeProof(t ProofType, pub wiop.PublicInput) ([]byte, error) {
	if t == ProofTypeRollupAggregation {
		proof, err := devmode.GnarkProve(pub)
		if err != nil {
			return nil, err
		}
		return devmode.GnarkEncode(proof)
	}
	sys, err := devmode.NewSystem()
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
// or the interpreter, and returns its validated output, framed with schema.
func executeGuest(
	binf *zkcdriver.BinaryFile, inputs map[string]bit.Array, schema uint16, gogen bool,
) (bit.Array, error) {
	output, errs := binf.Execute(inputs, vm.DEFAULT_EXECUTION_CONFIG.WithGoGen(gogen))
	return classifyGuestOutput(output, errs, schema)
}

// guestPublicInputs holds the l2-execution, the rollup or the aggregation public
// inputs, by proof type.
type guestPublicInputs struct {
	execution   PublicInputs
	rollup      RollupPublicInputs
	aggregation AggregationPublicInputs
}

// executeGuestPublicInputs runs the guest under zkc Execute and returns its
// output (hash || frame) and the public inputs of proof type t.
func executeGuestPublicInputs(
	binf *zkcdriver.BinaryFile, inputs map[string]bit.Array, t ProofType, gogen bool,
) (out []byte, pi guestPublicInputs, err error) {
	schema, err := outputSchemaID(t)
	if err != nil {
		return nil, pi, err
	}
	guestOutput, err := executeGuest(binf, inputs, schema, gogen)
	if err != nil {
		return nil, pi, err
	}
	out = guestOutput.Bytes()
	switch schema {
	case rollupOutputSchemaID:
		pi.rollup, err = decodeRollupPublicInputs(out[guestOutputHashSize:])
	case aggregationOutputSchemaID:
		pi.aggregation, err = decodeAggregationPublicInputs(out[guestOutputHashSize:])
	default:
		pi.execution, err = decodeGuestPublicInputs(out[guestOutputHashSize:])
	}
	if err != nil {
		return nil, pi, fmt.Errorf("decoding the guest public inputs: %w", err)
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

// checkGuestOutputFrame checks the spec frame of the guest output: hash is
// keccak256(schema || public inputs) and framed is schema || public inputs. The
// public inputs are bound by the hash, which dev-partial checks against the
// trace; the native runner check, when set, compares the whole output.
func checkGuestOutputFrame(hash, framed []byte, schema uint16) error {
	if len(framed) < guestOutputSchemaIDSize {
		return fmt.Errorf("%d bytes after the hash, shorter than the schema id", len(framed))
	}
	if !bytes.Equal(hash, keccak256(framed)) {
		return errors.New("hash does not match keccak256(schema id || public inputs)")
	}
	if got := binary.BigEndian.Uint16(framed); got != schema {
		return fmt.Errorf("schema id is 0x%04x, want 0x%04x", got, schema)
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

// proveFull is the real proving path: it runs the guest, proves its trace and
// returns the public inputs decoded from its output, with the proof of the
// root of the conglomeration tree. Payload is the guest input, as in dev-zkvm.
func (c *Core) proveFull(ctx context.Context, job Job) Result {
	g, err := c.loadGuest(job.GuestProgramID)
	if err != nil {
		return failResult(job.ID, err)
	}
	inputs, err := c.buildInputs(job, g)
	if err != nil {
		return failResult(job.ID, fmt.Errorf("building inputs: %w", err))
	}

	// As in dev-partial: the lazy trace keeps no output.
	out, pi, err := executeGuestPublicInputs(c.driver.BinaryFile, inputs, job.Type, c.cfg.GoGen)
	if err != nil {
		return failResult(job.ID, err)
	}

	node, numShards, err := c.runProve(ctx, &zkcdriver.PreReadInputs{Inputs: inputs}, job.ShardIndexes, job.Type)
	if err != nil {
		return failResult(job.ID, err)
	}
	// A strict subset of the shards is a conglomeration node for the
	// orchestrator to merge further, never a final proof.
	if uint(len(node.Coverage)) != numShards {
		return Result{JobID: job.ID, Status: ResultStatusNode, Node: &node, NumShards: numShards}
	}
	proofBytes, programVK, err := c.rootProof(job.Type, node, out[:guestOutputHashSize])
	if err != nil {
		return failResult(job.ID, err)
	}

	return Result{
		JobID:                   job.ID,
		Status:                  ResultStatusOK,
		ProofBytes:              proofBytes,
		PublicInputs:            pi.execution,
		RollupPublicInputs:      pi.rollup,
		AggregationPublicInputs: pi.aggregation,
		GuestOutput:             out,
		ProgramVK:               programVK,
	}
}

// rootProof returns the final proof of a job of type t from root, the root of
// its conglomeration tree, and the program VK it proves. The guest output
// hash in the root's statement must be hash. A proof read by a guest is the
// image of the root proof, for the guest base.
func (c *Core) rootProof(t ProofType, root conglomeration.Node, hash []byte) ([]byte, [32]byte, error) {
	target, err := TargetOf(t)
	if err != nil {
		return nil, [32]byte{}, err
	}
	if c.tree == nil || c.tree.Roots[target] == nil {
		return nil, [32]byte{}, fmt.Errorf(
			"no conglomeration root for the %s verifier with shard_size %d: a shard proof is not a final proof",
			target, c.cfg.ShardSize)
	}
	sys := c.tree.Roots[target].System()
	for i, b := range risc5.GetGuestPublicOutputs(sys, root.Pub) {
		if got := b.Uint64(); got != uint64(hash[i]) {
			return nil, [32]byte{}, fmt.Errorf("traced guest output byte %d is %d, the executed one %d", i, got, hash[i])
		}
	}
	programVK := field.OctupletToBytes(risc5.GetProgramVK(sys, root.Pub))
	if target == conglomeration.TargetGnark {
		if c.wrapper == nil {
			return nil, [32]byte{}, errors.New("no gnark wrapper of the root: set assets_dir")
		}
		proof, err := c.wrapper.wrap(root)
		if err != nil {
			return nil, [32]byte{}, fmt.Errorf("wrapping the root proof: %w", err)
		}
		return proof, programVK, nil
	}
	input, err := proofserialization.Project(sys, root.Proof, root.Pub)
	if err != nil {
		return nil, [32]byte{}, fmt.Errorf("projecting the root proof: %w", err)
	}
	img, err := proofserialization.Encode(input, proofserialization.GuestBase)
	if err != nil {
		return nil, [32]byte{}, fmt.Errorf("encoding the root proof: %w", err)
	}
	return img, programVK, nil
}

// buildInputs converts a Job's Payload into the guest and memory inputs ZkC
// expects for guest g.
func (c *Core) buildInputs(job Job, g guestProgram) (map[string]bit.Array, error) {
	if err := sanityCheckJobs(job, c.cfg.ShardSize); err != nil {
		return nil, err
	}
	return c.encodeGuestInputs(job, g)
}

// encodeGuestInputs converts a Job's Payload into the guest and memory inputs
// ZkC expects. An l2-execution job passes the whole extended (0x0002) input
// and lets the guest conflate the range; a conflation disagreement surfaces
// as a native runner check failure, not silent corruption.
func (c *Core) encodeGuestInputs(job Job, g guestProgram) (map[string]bit.Array, error) {
	dataBlobs, err := elfmapping.NewData(
		elfmapping.DefaultInputOrigin,
		decodePayload(job),
		elfmapping.WithLengthPrefix(),
	)
	if err != nil {
		return nil, fmt.Errorf("building data section: %w", err)
	}
	inputs, err := elfmapping.EncodeInputs(g.program, dataBlobs)
	if err != nil {
		return nil, err
	}
	maps.Copy(inputs, g.decoded.EncodeInputs())
	return inputs, nil
}

func sanityCheckJobs(job Job, shardSize uint64) error {
	if _, err := checkShardIndexes(job.ShardIndexes, shardSize); err != nil {
		return fmt.Errorf("shard indexes: %w", err)
	}

	// Inverted ranges are malformed input.
	if job.EndBlock < job.StartBlock {
		return fmt.Errorf("invalid block range [%d, %d]: EndBlock < StartBlock",
			job.StartBlock, job.EndBlock)
	}

	return nil
}

// Tree returns the conglomeration tree of full, which the verifier assets are
// generated from. It is nil without sharding and in the other modes.
func (c *Core) Tree() *conglomeration.Tree { return c.tree }

// rootWrapper makes the proof L1 reads from a root of the gnark target.
type rootWrapper interface {
	wrap(root conglomeration.Node) ([]byte, error)
}

// gnarkWrapper is the rootWrapper of full: the PLONK proof that the root
// proof verifies.
type gnarkWrapper struct{ w *gnarkwrap.Wrapper }

func (g gnarkWrapper) wrap(root conglomeration.Node) ([]byte, error) {
	return g.w.Prove(root.Proof, root.Pub)
}

// dummyWrapper is the rootWrapper of dev-full-dummy-wrap: a gnark devmode
// proof of the root's statement, which says nothing of the root proof.
type dummyWrapper struct{}

func (dummyWrapper) wrap(root conglomeration.Node) ([]byte, error) {
	proof, err := devmode.GnarkProve(root.Pub)
	if err != nil {
		return nil, err
	}
	return devmode.GnarkEncode(proof)
}

// runProve lazily traces the inputs, proves and verifies the shards of
// shardIndexes (all of them if empty) [Config.ShardWorkers] at a time, so that
// only those shards are materialised at any moment rather than the whole
// trace, and conglomerates the shard proofs as they arrive. It returns the
// resulting node and the trace's shard count; the node is the root, and has
// passed the root checks, iff it covers every shard. Without sharding, the
// single shard's proof is returned as is: the in-shard message-bus check
// already applies.
func (c *Core) runProve(
	ctx context.Context,
	preRead *zkcdriver.PreReadInputs,
	shardIndexes []uint,
	t ProofType,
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
	isRoot := len(indexes) == int(numShards)
	needsMerger := len(indexes) > 1 || (isRoot && c.cfg.ShardSize > 0)
	if needsMerger && c.merger == nil {
		return conglomeration.Node{}, 0, fmt.Errorf("conglomerating %d of %d shards needs the recursion machine: %w",
			len(indexes), numShards, ErrNotImplemented)
	}
	// The root of the job's target verifier, for the last merge.
	var finalizer conglomeration.Finalizer
	if isRoot && c.cfg.ShardSize > 0 {
		target, err := TargetOf(t)
		if err != nil {
			return conglomeration.Node{}, 0, err
		}
		if finalizer = c.roots[target]; finalizer == nil {
			return conglomeration.Node{}, 0, fmt.Errorf("this prover has no conglomeration root for the %s verifier", target)
		}
	}
	if needsMerger {
		logrus.Warnf("Conglomerating %d of %d shards with %T", len(indexes), numShards, c.merger)
	}
	if !isRoot {
		logrus.Infof("Proving %d of %d shards: the result is a conglomeration node, not a final proof", len(indexes), numShards)
	}

	// Without a merger there is a single shard, whose proof is the result as
	// is: no reducer, which would lift it through the merger.
	var reducer *conglomeration.Reducer
	if needsMerger {
		reducer = conglomeration.NewReducer(c.merger, conglomeration.DefaultMaxInFlightMerges)
	}
	if reducer == nil {
		node, err := c.proveOneShard(ctx, lazyTrace, indexes[0])
		if err != nil {
			return conglomeration.Node{}, 0, err
		}
		return node, numShards, nil
	}
	if err := c.proveShards(ctx, lazyTrace, indexes, reducer); err != nil {
		return conglomeration.Node{}, 0, err
	}
	// The last merge is the root merge when every shard is covered.
	var last func([]conglomeration.Node) (conglomeration.Node, error)
	if finalizer != nil {
		last = func(children []conglomeration.Node) (conglomeration.Node, error) {
			return finalizer.Finalize(children, numShards)
		}
	}
	root, err := reducer.Close(last)
	if err != nil {
		return conglomeration.Node{}, 0, fmt.Errorf("merging: %w", err)
	}
	return root, numShards, nil
}

// shardSizeHint says what to change when shard i does not fit in a column. A
// smaller shard_size does not shrink every module: blobs_data follows the
// block input, and most of ram in shard 0 is there whatever the input
// (LFDT-Lineth/zkc#2346).
func (c *Core) shardSizeHint(i uint) string {
	switch {
	case c.cfg.ShardSize == 0:
		return "set shard_size to split the trace into shards"
	case i == 0:
		return "use a smaller shard_size; it does not help for ram in shard 0 or for blobs_data, " +
			"which do not follow shard_size"
	default:
		return "use a smaller shard_size; it does not help for blobs_data, which follows the block input"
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

// decodePayload extracts the guest input bytes from a Job's Payload.
// Today it is a pass-through; request adapters already do protocol-specific
// encoding before constructing Jobs.
func decodePayload(job Job) []byte {
	return job.Payload
}

func failResult(jobID string, err error) Result {
	return Result{JobID: jobID, Status: ResultStatusFailed, Err: err}
}
