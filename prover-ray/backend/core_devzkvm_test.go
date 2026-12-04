package backend

import (
	"context"
	"encoding/binary"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	minimal_elf "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/minimal-elf"
	"github.com/LFDT-Lineth/zkc/pkg/util/collection/bit"
	"github.com/LFDT-Lineth/zkc/pkg/zkc/vm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// specFrame builds keccak256(schema || pi) || schema || pi, the spec layout.
func specFrame(schema uint16, pi []byte) []byte {
	framed := binary.BigEndian.AppendUint16(nil, schema)
	framed = append(framed, pi...)
	return append(keccak256(framed), framed...)
}

// samplePublicInputs stands in for SSZ(public inputs); the frame check does not
// read them.
var samplePublicInputs = []byte("public inputs")

func TestClassifyGuestOutput(t *testing.T) {
	valid := specFrame(l2ExecutionOutputSchemaID, samplePublicInputs)

	t.Run("valid output is returned", func(t *testing.T) {
		got, err := classifyGuestOutput(guestOutputs(valid), nil, l2ExecutionOutputSchemaID)
		require.NoError(t, err)
		assert.Equal(t, bitsFromBytes(valid...), got)
	})

	t.Run("guest rejection is distinguished from a VM bug", func(t *testing.T) {
		errs := []error{&vm.Failure{Message: "block 42 invalid: bad state root"}}
		_, err := classifyGuestOutput(nil, errs, l2ExecutionOutputSchemaID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "guest rejected the block")
		assert.Contains(t, err.Error(), "bad state root")
	})

	t.Run("internal VM error is reported as such", func(t *testing.T) {
		_, err := classifyGuestOutput(nil, []error{fmt.Errorf("interpreter panic")}, l2ExecutionOutputSchemaID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "guest VM execution failed")
	})

	t.Run("missing output means the block was rejected", func(t *testing.T) {
		_, err := classifyGuestOutput(map[string]bit.Array{"other": bitsFromBytes(1)}, nil, l2ExecutionOutputSchemaID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no guest_output")
	})

	t.Run("a single blob in guest_output is not the split frame", func(t *testing.T) {
		out := map[string]bit.Array{guestOutputMemory: bitsFromBytes(valid...)}
		_, err := classifyGuestOutput(out, nil, l2ExecutionOutputSchemaID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), fmt.Sprintf("guest wrote %d bytes to guest_output, want the 32-byte hash", len(valid)))
	})

	t.Run("hash without guest_log is reported", func(t *testing.T) {
		out := map[string]bit.Array{guestOutputMemory: bitsFromBytes(valid[:guestOutputHashSize]...)}
		_, err := classifyGuestOutput(out, nil, l2ExecutionOutputSchemaID)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "guest wrote the hash but no guest_log")
	})

	badHash := specFrame(l2ExecutionOutputSchemaID, samplePublicInputs)
	badHash[0] ^= 0xff

	rejected := map[string]struct {
		out     []byte
		wantErr string
	}{
		"hash mismatch":   {badHash, "hash does not match"},
		"wrong schema id": {specFrame(0x0002, samplePublicInputs), "schema id is 0x0002, want 0x0003"},
		"too short":       {make([]byte, 33), "shorter than the schema id"},
	}
	for name, tc := range rejected {
		t.Run(name, func(t *testing.T) {
			_, err := classifyGuestOutput(guestOutputs(tc.out), nil, l2ExecutionOutputSchemaID)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "guest_output does not follow the spec")
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}

	t.Run("rollup output is accepted for the rollup schema only", func(t *testing.T) {
		rollup := specFrame(rollupOutputSchemaID, samplePublicInputs)
		got, err := classifyGuestOutput(guestOutputs(rollup), nil, rollupOutputSchemaID)
		require.NoError(t, err)
		assert.Equal(t, rollup, got.Bytes())

		_, err = classifyGuestOutput(guestOutputs(rollup), nil, l2ExecutionOutputSchemaID)
		require.ErrorContains(t, err, "schema id is 0x0005, want 0x0003")
		_, err = classifyGuestOutput(guestOutputs(valid), nil, rollupOutputSchemaID)
		assert.ErrorContains(t, err, "schema id is 0x0003, want 0x0005")
	})
}

func bitsFromBytes(bytes ...byte) bit.Array {
	return bit.NewArray(bytes, uint(len(bytes)*8), bit.BigEndian)
}

// guestOutputs splits frame as the guest writes it: the first
// guestOutputHashSize bytes to guest_output and the rest to guest_log.
func guestOutputs(frame []byte) map[string]bit.Array {
	split := min(len(frame), guestOutputHashSize)
	return map[string]bit.Array{
		guestOutputMemory: bitsFromBytes(frame[:split]...),
		guestLogMemory:    bitsFromBytes(frame[split:]...),
	}
}

// TestProveDevZkVM runs dev-zkvm on guests that write a given output: it
// returns the public inputs decoded from the output, the output itself, and a
// devmode proof of the output hash.
func TestProveDevZkVM(t *testing.T) {
	hash, framed := referenceFrame(t)
	badHash := slices.Clone(hash)
	badHash[0] ^= 0xff
	// A well-hashed frame whose public inputs are shorter than the fixed head.
	shortFrame := framed[:guestOutputSchemaIDSize+10]

	dir := t.TempDir()
	valid := writeGuest(t, dir, minimal_elf.OutputAndLogELF(hash, framed))
	wrongHash := writeGuest(t, dir, minimal_elf.OutputAndLogELF(badHash, framed))
	shortInputs := writeGuest(t, dir, minimal_elf.OutputAndLogELF(keccak256(shortFrame), shortFrame))

	c, err := New(Config{Mode: ProverModeDevZkVM, GuestsDir: dir})
	require.NoError(t, err)
	prove := func(id [32]byte) Result {
		return c.Prove(context.Background(), Job{ID: "dev-zkvm", Type: ProofTypeL2Execution, GuestProgramID: id})
	}

	t.Run("valid output", func(t *testing.T) {
		result := prove(valid)
		require.Equal(t, ResultStatusOK, result.Status, "prove err: %v", result.Err)
		assert.Equal(t, referencePublicInputs(t), result.PublicInputs, "the public inputs should be decoded from the guest output")
		assert.Equal(t, slices.Concat(hash, framed), result.GuestOutput, "the guest output should be returned for the native runner check")
		assert.Equal(t, devmodeImage(t, hash), result.ProofBytes, "the proof should be a devmode proof of the output hash")
		assert.Equal(t, [32]byte{}, result.ProgramVK, "the VK should be the one in the devmode proof, zero in dev modes")
	})

	t.Run("hash does not match the frame", func(t *testing.T) {
		result := prove(wrongHash)
		assert.Equal(t, ResultStatusFailed, result.Status)
		assert.ErrorContains(t, result.Err, "hash does not match")
	})

	t.Run("public inputs do not decode", func(t *testing.T) {
		result := prove(shortInputs)
		assert.Equal(t, ResultStatusFailed, result.Status)
		assert.ErrorContains(t, result.Err, "fixed head")
	})

	testProveRollup(t, ProverModeDevZkVM)
	testProveAggregation(t, ProverModeDevZkVM)
}

// testProveRollup runs mode on a guest that writes the reference rollup output.
func testProveRollup(t *testing.T, mode ProverMode) {
	t.Helper()
	hash, framed := referenceRollupFrame(t)
	dir := t.TempDir()
	rollup := writeGuest(t, dir, minimal_elf.OutputAndLogELF(hash, framed))
	c, err := New(Config{Mode: mode, GuestsDir: dir})
	require.NoError(t, err)
	prove := func(proofType ProofType) Result {
		return c.Prove(context.Background(), Job{ID: string(mode), Type: proofType, GuestProgramID: rollup})
	}

	t.Run("rollup output", func(t *testing.T) {
		result := prove(ProofTypeRollup)
		require.Equal(t, ResultStatusOK, result.Status, "prove err: %v", result.Err)
		assert.Equal(t, referenceRollupPublicInputs(t), result.RollupPublicInputs,
			"the rollup public inputs should be decoded from the guest output")
		assert.Equal(t, PublicInputs{}, result.PublicInputs, "a rollup job has no l2-execution public inputs")
		assert.Equal(t, slices.Concat(hash, framed), result.GuestOutput)
		assert.Equal(t, devmodeImage(t, hash), result.ProofBytes, "the proof should be a devmode proof of the output hash")
	})

	t.Run("rollup output on an l2-execution job", func(t *testing.T) {
		result := prove(ProofTypeL2Execution)
		assert.Equal(t, ResultStatusFailed, result.Status)
		assert.ErrorContains(t, result.Err, "schema id is 0x0005, want 0x0003")
	})
}

// testProveAggregation runs mode on a guest that writes the reference
// aggregation output.
func testProveAggregation(t *testing.T, mode ProverMode) {
	t.Helper()
	hash, framed := aggregationFrame(t, referenceAggregationOutput)
	dir := t.TempDir()
	aggregation := writeGuest(t, dir, minimal_elf.OutputAndLogELF(hash, framed))
	c, err := New(Config{Mode: mode, GuestsDir: dir})
	require.NoError(t, err)
	prove := func(proofType ProofType) Result {
		return c.Prove(context.Background(), Job{ID: string(mode), Type: proofType, GuestProgramID: aggregation})
	}

	t.Run("aggregation output", func(t *testing.T) {
		result := prove(ProofTypeRollupAggregation)
		require.Equal(t, ResultStatusOK, result.Status, "prove err: %v", result.Err)
		assert.Equal(t, referenceAggregationPublicInputs(t), result.AggregationPublicInputs,
			"the aggregation public inputs should be decoded from the guest output")
		assert.Equal(t, slices.Concat(hash, framed), result.GuestOutput)
		assert.Len(t, result.ProofBytes, solidityPLONKProofSize, "the proof should be a gnark PLONK proof for L1")
	})

	t.Run("aggregation output on a rollup job", func(t *testing.T) {
		result := prove(ProofTypeRollup)
		assert.Equal(t, ResultStatusFailed, result.Status)
		assert.ErrorContains(t, result.Err, "schema id is 0x0007, want 0x0005")
	})
}

// TestCore_Close checks that Close removes the gogen binaries of a Core, and
// that it is a no-op when gogen is off.
func TestCore_Close(t *testing.T) {
	tmp := t.TempDir()
	hash, framed := referenceFrame(t)
	dir := t.TempDir()
	id := writeGuest(t, dir, minimal_elf.OutputAndLogELF(hash, framed))

	t.Run("gogen on", func(t *testing.T) {
		_, err := exec.LookPath("go")
		require.NoError(t, err, "the Go toolchain should be on PATH to run gogen")
		t.Setenv("TMPDIR", tmp)
		c, err := New(Config{Mode: ProverModeDevZkVM, GuestsDir: dir, GoGen: true})
		require.NoError(t, err)
		result := c.Prove(context.Background(), Job{ID: "close", Type: ProofTypeL2Execution, GuestProgramID: id})
		require.Equal(t, ResultStatusOK, result.Status, "err: %v", result.Err)

		require.NoError(t, c.Close())
		left, err := filepath.Glob(filepath.Join(tmp, "zkcgen*"))
		require.NoError(t, err)
		assert.Empty(t, left, "Close should remove the gogen binaries")
	})

	t.Run("gogen off", func(t *testing.T) {
		c, err := New(Config{Mode: ProverModeDevZkVM, GuestsDir: dir})
		require.NoError(t, err)
		assert.NoError(t, c.Close())
	})
}

// TestProveDevZkVM_GoGen checks that gogen gives the interpreter's output and needs the Go toolchain.
func TestProveDevZkVM_GoGen(t *testing.T) {
	hash, framed := referenceFrame(t)
	dir := t.TempDir()
	id := writeGuest(t, dir, minimal_elf.OutputAndLogELF(hash, framed))
	core := func(gogen bool) *Core {
		c, err := New(Config{Mode: ProverModeDevZkVM, GuestsDir: dir, GoGen: gogen})
		require.NoError(t, err)
		return c
	}
	interpreter, generated := core(false), core(true)
	prove := func(c *Core) Result {
		return c.Prove(context.Background(), Job{ID: "gogen", Type: ProofTypeL2Execution, GuestProgramID: id})
	}

	t.Run("same output as the interpreter", func(t *testing.T) {
		_, err := exec.LookPath("go")
		require.NoError(t, err, "the Go toolchain should be on PATH to run gogen")
		want, got := prove(interpreter), prove(generated)
		require.Equal(t, ResultStatusOK, want.Status, "interpreter err: %v", want.Err)
		require.Equal(t, ResultStatusOK, got.Status, "gogen err: %v", got.Err)
		assert.Equal(t, want.GuestOutput, got.GuestOutput)
		assert.Equal(t, want.PublicInputs, got.PublicInputs)
	})

	t.Run("gogen needs the Go toolchain", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		result := prove(core(true))
		assert.Equal(t, ResultStatusFailed, result.Status)
		require.Error(t, result.Err, "gogen should fail without the Go toolchain")
		assert.Equal(t, ResultStatusOK, prove(interpreter).Status, "the interpreter needs no Go toolchain")
	})
}
