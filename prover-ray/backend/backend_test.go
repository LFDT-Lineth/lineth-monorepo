package backend

import (
	"bytes"
	"fmt"
	"sync"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/predecoding"
	minimal_elf "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/minimal-elf"
	"github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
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
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New(tc.cfg)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

// TestNew_WarnsWithoutShardSize checks that full and dev-partial warn when
// shard_size is not set, and only then.
func TestNew_WarnsWithoutShardSize(t *testing.T) {
	for _, mode := range []ProverMode{ProverModeFull, ProverModeDevPartial} {
		for _, shardSize := range []uint64{0, 100} {
			t.Run(fmt.Sprintf("%s shard_size=%d", mode, shardSize), func(t *testing.T) {
				hook := new(logtest.Hook)
				hooks := logrus.StandardLogger().ReplaceHooks(logrus.LevelHooks{})
				logrus.AddHook(hook)
				t.Cleanup(func() { logrus.StandardLogger().ReplaceHooks(hooks) })

				_, err := New(Config{Mode: mode, GuestsDir: t.TempDir(), ShardSize: shardSize})
				require.NoError(t, err)

				want := string(mode) + " without shard_size: a real block does not fit in one shard"
				warned := false
				for _, e := range hook.AllEntries() {
					warned = warned || (e.Level == logrus.WarnLevel && e.Message == want)
				}
				assert.Equal(t, shardSize == 0, warned, "warned %q", want)
			})
		}
	}
}
