package aggregation

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/guests"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/ssz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// aggregationGuest holds the guest's build output and its committed sample: a
// request with real devmode inner proofs, and the output the guest gives.
const aggregationGuest = "../../../../../riscv-guests/rollup_aggregation"

// stage writes elf into a fresh guests folder under its release name, as
// prover-ray/scripts/stage-guest.sh does.
func stage(t *testing.T, elf []byte) (string, [32]byte) {
	t.Helper()
	dir := t.TempDir()
	id := guests.ProgramID(elf)
	name := fmt.Sprintf("%s-v0.0.0-dev-%x.elf", guestName, id[:])
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), elf, 0o600)) //nolint:gosec // G703: test-controlled path
	return dir, id
}

// The fixtures must not depend on which guest was picked, so FindGuest
// accepts exactly one aggregation ELF and reads its Program ID from the name.
func TestFindGuest(t *testing.T) {
	t.Run("one staged guest", func(t *testing.T) {
		dir, id := stage(t, []byte("not a real elf"))
		g, err := FindGuest(dir)
		require.NoError(t, err)
		assert.Equal(t, Guest{Dir: dir, ProgramID: id}, g)
	})
	t.Run("none staged", func(t *testing.T) {
		_, err := FindGuest(t.TempDir())
		assert.ErrorContains(t, err, "found 0")
	})
	t.Run("two staged: ambiguous", func(t *testing.T) {
		dir, _ := stage(t, []byte("elf one"))
		id := guests.ProgramID([]byte("elf two"))
		name := fmt.Sprintf("%s-v0.0.1-%x.elf", guestName, id[:])
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("elf two"), 0o600))
		_, err := FindGuest(dir)
		assert.ErrorContains(t, err, "found 2")
	})
	t.Run("bad Program ID in the name", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, guestName+"-v0.0.0-xyz.elf"), nil, 0o600))
		_, err := FindGuest(dir)
		assert.ErrorContains(t, err, "unexpected ELF name")
	})
}

// A staged ELF whose bytes do not hash to the Program ID in its name must not
// run: the fixtures would claim a guest that did not produce them.
func TestRunRejectsWrongELF(t *testing.T) {
	dir := t.TempDir()
	var id [32]byte
	id[0] = 1
	name := fmt.Sprintf("%s-v0.0.0-%x.elf", guestName, id[:])
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("tampered"), 0o600))
	g, err := FindGuest(dir)
	require.NoError(t, err)
	_, err = Run(context.Background(), g, nil)
	assert.Error(t, err)
}

// realGuest stages the built aggregation guest, or skips: running it needs
// REAL_GUEST_TESTS=1 and `make -C riscv-guests/rollup_aggregation compile`.
func realGuest(t *testing.T) Guest {
	t.Helper()
	if os.Getenv("REAL_GUEST_TESTS") == "" {
		t.Skip("set REAL_GUEST_TESTS=1 to run the real aggregation guest")
	}
	elf, err := os.ReadFile(filepath.Join(aggregationGuest, "zig-out/bin/rollup_aggregation_guest"))
	require.NoError(t, err, "run make -C riscv-guests/rollup_aggregation compile")
	dir, _ := stage(t, elf)
	g, err := FindGuest(dir)
	require.NoError(t, err)
	return g
}

// The runner returns the guest's own output, byte for byte, on the guest's
// committed sample (real devmode inner proofs).
//
//	REAL_GUEST_TESTS=1 go test ./cmd/contract-fixtures/internal/aggregation -v
func TestRunSample(t *testing.T) {
	g := realGuest(t)
	request, err := os.ReadFile(filepath.Join(aggregationGuest, "test/testdata/sample.request.ssz"))
	require.NoError(t, err)
	want, err := os.ReadFile(filepath.Join(aggregationGuest, "test/testdata/sample.output.bin"))
	require.NoError(t, err)

	out, err := Run(context.Background(), g, request)
	require.NoError(t, err)
	assert.Equal(t, want, out.GuestOutput, "the output should be the guest's committed sample output")
	assert.Len(t, out.Proof, 768, "the proof should be a gnark PLONK proof in the Solidity layout")
	assert.NotEqual(t, [32]byte{}, out.ProgramVK, "dev-zkvm derives a non-zero VK from the Program ID")
}

// The core of option C: a request built in Go from made-up rollup values is
// accepted by the real guest, and its output carries those values. One rollup
// of one block, with one L2→L1 message in that block.
func TestRunMadeUpRequest(t *testing.T) {
	g := realGuest(t)
	b := func(v byte) [32]byte { return [32]byte(bytes.Repeat([]byte{v}, 32)) }
	message := b(0x4d)
	rollup := Rollup{
		StartBlockNumber: 1,
		ProgramID:        b(0x70),
		PublicInputs: ssz.RollupPublicInputs{
			EndBlockNumber:                        1,
			EndBlockTimestamp:                     1_700_000_001,
			EndL1L2BridgeRollingHash:              b(0x0b),
			EndL1L2BridgeRollingHashMessageNumber: 1,
			DynamicChainConfigHash:                b(0xcc),
			ParentDataRollingHash:                 [32]byte{},
			EndDataRollingHash:                    b(0xd1),
			ParentBlockHash:                       b(0xa0),
			EndBlockHash:                          b(0xa1),
			L2L1Messages:                          [][32]byte{message},
			ProgramVKs:                            [][32]byte{b(0x01)},
			BlockCount:                            1,
			L2MessagingBlocksOffsets:              []uint16{1},
		},
	}
	request, vks, err := BuildRequest([]Rollup{rollup})
	require.NoError(t, err)

	out, err := Run(context.Background(), g, request)
	require.NoError(t, err)
	pi := out.PublicInputs
	assert.Equal(t, uint64(1), pi.EndBlockNumber)
	assert.Equal(t, rollup.PublicInputs.EndBlockHash, pi.EndBlockHash)
	assert.Equal(t, rollup.PublicInputs.EndDataRollingHash, pi.EndDataRollingHash)
	assert.Len(t, pi.L2L1Roots, 1, "one message makes one tree")
	assert.Equal(t, []uint16{1}, pi.L2MessagingBlocksOffsets)
	// The guest lists every program VK it saw, distinct and ascending: those
	// the rollup declares (its execution proofs') and the rollup proof's own.
	// L1 must allow all of them (programKeys), so start.json lists them.
	assert.Equal(t, [][32]byte{b(0x01), vks[0]}, pi.ProgramVKs)
}
