package backend

import (
	"bytes"
	"fmt"
	"sync"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/predecoding"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	minimal_elf "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/minimal-elf"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCore_BuildInputs_UsesPrecomputedELFBlobs(t *testing.T) {
	g := prepareTestProgram(t)
	c := &Core{}

	payload1 := []byte{0x01, 0x02}
	payload2 := []byte{0xFF, 0xFE}

	inputs1, err := c.buildInputs(Job{Payload: payload1}, g)
	require.NoError(t, err)
	inputs2, err := c.buildInputs(Job{Payload: payload2}, g)
	require.NoError(t, err)

	assert.NotEqual(t, inputs1["blobs_data"], inputs2["blobs_data"], "different payloads must produce different blobs_data")
	assert.Equal(t, inputs1["entry_point_and_blobs_count"], inputs2["entry_point_and_blobs_count"], "same ELF must produce identical entry_point_and_blobs_count")
}

func TestCore_BuildInputs_MatchesBuildZkcInputs(t *testing.T) {
	g := prepareTestProgram(t)
	c := &Core{}

	ssz := []byte{0xAA, 0xBB}

	// Core.buildInputs (precomputed path) must produce identical output to
	// buildZkcInputs (parse-every-call helper).
	fromCore, err := c.buildInputs(Job{Payload: ssz}, g)
	require.NoError(t, err)

	fromFull, err := predecoding.PrepareInputs(minimal_elf.MinimalElfProgram, ssz)
	require.NoError(t, err)

	assert.Equal(t, fromFull, fromCore, "precomputed path must produce identical output to buildZkcInputs")
}

func TestCore_BuildInputs_DoesNotMutateCachedProgram(t *testing.T) {
	g := prepareTestProgram(t)
	c := &Core{}
	wantProgramData := append([]byte(nil), g.program.Blobs[0].Data...)
	wantDecoded := append([]byte(nil), g.decoded.Decoded...)

	const workers = 16
	errors := make(chan error, workers)
	var wait sync.WaitGroup
	for i := range workers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			inputs, err := c.buildInputs(Job{Payload: []byte{byte(i)}}, g)
			if err != nil {
				errors <- err
				return
			}
			if got := inputs[predecoding.DecodedInput]; !bytes.Equal(got.Bytes(), wantDecoded) {
				errors <- fmt.Errorf("worker %d received mutated decoded input", i)
			}
		}()
	}
	wait.Wait()
	close(errors)
	for err := range errors {
		require.NoError(t, err)
	}
	assert.Equal(t, wantProgramData, g.program.Blobs[0].Data)
	assert.Equal(t, wantDecoded, g.decoded.Decoded)
}

// TestNew checks that New needs no guest ELF, the guest being loaded per job,
// and that full uses the circuit embedded in the prover.
func TestNew(t *testing.T) {
	c, err := New(Config{GuestsDir: t.TempDir()})
	require.NoError(t, err, "an empty guests folder is enough to start")

	binF, err := embedded.CompiledBinaryFile()
	require.NoError(t, err)
	want, err := binF.MarshalBinary()
	require.NoError(t, err)
	got, err := c.driver.BinaryFile.MarshalBinary()
	require.NoError(t, err)
	assert.True(t, bytes.Equal(want, got), "the driver should use the embedded circuit")
}

func prepareTestProgram(t *testing.T) guestProgram {
	t.Helper()
	g, err := parseGuest(minimal_elf.MinimalElfProgram)
	require.NoError(t, err)
	return g
}

// TestNew_Errors verifies that New reports missing startup inputs.
func TestNew_Errors(t *testing.T) {
	cases := []struct {
		name    string
		cfg     Config
		wantErr string
	}{
		{"MissingGuestsDir",
			Config{Mode: ProverModeFull},
			"guests folder"},
		{"DevZkVMMissingGuestsDir",
			Config{Mode: ProverModeDevZkVM},
			"guests folder"},
		{"DevMockRejectsProfile",
			Config{Mode: ProverModeDevMock, Profile: profile.Test()},
			"does not use a system profile"},
		{"DevZkVMRejectsProfile",
			Config{Mode: ProverModeDevZkVM, GuestsDir: t.TempDir(), Profile: profile.Test()},
			"does not use a system profile"},
		{"InvalidProfile",
			Config{Mode: ProverModeFull, GuestsDir: t.TempDir(), Profile: profile.Test().WithShardSizes(0, 100)},
			"invalid system profile"},
		{"FullRejectsUnsharded",
			Config{Mode: ProverModeFull, GuestsDir: t.TempDir(), Profile: profile.Test().WithoutSharding()},
			"full mode requires sharding"},
		{"FullRejectsNilShardPCS",
			Config{Mode: ProverModeFull, GuestsDir: t.TempDir(), Profile: profile.DevPartial()},
			"no shard PCS options"},
		{"FullRejectsNilNodePCS",
			Config{Mode: ProverModeFull, GuestsDir: t.TempDir(), Profile: func() profile.SystemProfile {
				p := profile.Test()
				p.Node = nil
				return p
			}()},
			"no node PCS options"},
		{"FullRejectsEmptyRoots",
			Config{Mode: ProverModeFull, GuestsDir: t.TempDir(), Profile: func() profile.SystemProfile {
				p := profile.Test()
				p.Roots = nil
				return p
			}()},
			"no root PCS options"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New(tc.cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// TestNew_DefaultProfileSharding checks that full and dev-partial load their
// compiled-in profiles: full compiles its shard PCS from profile.Full, and both
// split shard 0 after one R5 cycle and subsequent shards at 1,000,000 cycles.
func TestNew_DefaultProfileSharding(t *testing.T) {
	dir := t.TempDir()
	elf, _ := minimal_elf.AllInOneElfProgram()
	id := writeGuest(t, dir, elf)

	for _, mode := range []ProverMode{ProverModeFull, ProverModeDevPartial} {
		t.Run(string(mode), func(t *testing.T) {
			c, err := New(Config{Mode: mode, GuestsDir: dir})
			require.NoError(t, err)

			assert.Equal(t, uint64(1), c.profile.FirstShardSize)
			assert.Equal(t, uint64(1_000_000), c.profile.ShardSize)
			if mode == ProverModeFull {
				assert.Equal(t, 2, pcs.RSBlowup(c.sys))
				assert.Equal(t, 229, pcs.FRINumQueries(c.sys))
			}

			g, err := c.loadGuest(id)
			require.NoError(t, err)
			inputs, err := c.encodeGuestInputs(Job{GuestProgramID: id}, g)
			require.NoError(t, err)
			// Trace with the driver's TracingConfig directly (without
			// PadToMinSizes, which pads every module to at least 4 rows) to
			// observe the raw cycle count in shard 0.
			_, lazyOpt, errs := c.driver.BinaryFile.Trace(inputs, c.driver.TracingConfig)
			require.Empty(t, errs)
			lazyTrace := lazyOpt.Unwrap()
			require.Equal(t, uint(2), lazyTrace.Len(), "a ~300-cycle guest with (1, 1_000_000) splits into 2 shards")

			shard0, err := traceShard(lazyTrace, 0)
			require.NoError(t, err)
			shard1, err := traceShard(lazyTrace, 1)
			require.NoError(t, err)
			// Shard 0 holds the single first R5 cycle; shard 1 holds the rest.
			assert.Equal(t, uint(1), interpreterHeight(t, shard0), "shard 0 should hold 1 R5 cycle")
			assert.Greater(t, interpreterHeight(t, shard1), uint(1), "shard 1 should hold the remaining cycles")

		})
	}
}

func TestProofType_Target(t *testing.T) {
	cases := []struct {
		pt      ProofType
		want    targets.Target
		wantErr bool
	}{
		{ProofTypeL2Execution, targets.Zig, false},
		{ProofTypeRollup, targets.Zig, false},
		{ProofTypeRollupAggregation, targets.Gnark, false},
		{"", "", true},
		{"unknown", "", true},
	}
	for _, tc := range cases {
		got, err := tc.pt.Target()
		if tc.wantErr {
			require.Error(t, err, "proof type %q", tc.pt)
			continue
		}
		require.NoError(t, err, "proof type %q", tc.pt)
		assert.Equal(t, tc.want, got, "proof type %q", tc.pt)
	}
}

// interpreterHeight returns the unpadded height of the interpreter module in shard.
func interpreterHeight(t *testing.T, shard zkcdriver.Shard) uint {
	t.Helper()
	for i := range shard.Width() {
		mod := shard.Module(i)
		if mod.Name() == "interpreter" {
			return mod.Height()
		}
	}
	require.FailNow(t, "interpreter module not found in shard")
	return 0
}
