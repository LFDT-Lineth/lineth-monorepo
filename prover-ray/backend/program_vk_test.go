package backend

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/guests"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/messagebus"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	minimal_elf "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/minimal-elf"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestProgramVK checks that the program VK is the commitment to the program
// round, is bound to the program only, and cannot be forged.
func TestProgramVK(t *testing.T) {
	dir := t.TempDir()
	elf, _ := minimal_elf.AllInOneElfProgram()
	id := writeGuest(t, dir, elf)
	c, err := New(Config{GuestsDir: dir, Profile: profile.Test().WithoutSharding()})
	require.NoError(t, err)

	proof, pub, err := proveJob(c, Job{GuestProgramID: id})
	require.NoError(t, err)
	vk := risc5.GetProgramVK(c.sys, pub)
	assert.Equal(t, proof.Commitments[zkcdriver.ProgramRound], vk)
	assert.NotEqual(t, field.Octuplet{}, vk, "the program round must be committed")

	t.Run("from the ELF", func(t *testing.T) {
		got, err := ProgramVK(ProverModeFull, profile.Test().WithoutSharding(), elf)
		require.NoError(t, err)
		assert.Equal(t, field.OctupletToBytes(proof.Commitments[zkcdriver.ProgramRound]), got,
			"the VK computed from the ELF should be the program-round commitment of the proof")
	})

	t.Run("same program", func(t *testing.T) {
		other, otherPub, err := proveJob(c, Job{GuestProgramID: id, Payload: make([]byte, 1<<12)})
		require.NoError(t, err)
		require.NotEqual(t, proof.Commitments[1], other.Commitments[1], "the two executions must differ")
		assert.Equal(t, vk, risc5.GetProgramVK(c.sys, otherPub))
	})

	t.Run("other program on the same Core", func(t *testing.T) {
		otherElf, _ := minimal_elf.OutputELF(risc5.NumGuestPublicOutputs)
		otherID := writeGuest(t, dir, otherElf)
		otherProof, otherPub, err := proveJob(c, Job{GuestProgramID: otherID})
		require.NoError(t, err)
		assert.NotEqual(t, vk, risc5.GetProgramVK(c.sys, otherPub), "each job must prove the guest named by its own ID")

		got, err := ProgramVK(ProverModeFull, profile.Test().WithoutSharding(), otherElf)
		require.NoError(t, err)
		assert.Equal(t, field.OctupletToBytes(otherProof.Commitments[zkcdriver.ProgramRound]), got,
			"the VK computed from the ELF should be the program-round commitment of the proof")
	})

	t.Run("forged", func(t *testing.T) {
		_, pos := c.sys.LookupPublicInputByTag(risc5.ProgramVKPI, 0)
		forged := append(wiop.PublicInput(nil), pub...)
		limb := forged[pos].AsBase()
		limb.SetUint64(limb.Uint64() ^ 1)
		forged[pos] = field.ElemFromBase(limb)
		assert.ErrorIs(t, c.sys.Verify(proof, forged), risc5.ErrProgramVKMismatch)
	})

	t.Run("extension", func(t *testing.T) {
		// The VK limbs are declared base-field cells: an extension-tagged limb
		// is refused by the transcript replay, before the VK check runs.
		_, pos := c.sys.LookupPublicInputByTag(risc5.ProgramVKPI, 0)
		forged := append(wiop.PublicInput(nil), pub...)
		forged[pos] = field.ElemFromExt(forged[pos].AsExt())
		assert.ErrorContains(t, c.sys.Verify(proof, forged), "does not carry its declared field tag")
	})
}

// TestProgramVKSharded checks that, with sharding, the VK computed from the ELF
// is the program-round commitment of every shard proof: the first shard and a
// later one, which differ in size.
func TestProgramVKSharded(t *testing.T) {
	dir := t.TempDir()
	elf, _ := minimal_elf.AllInOneElfProgram()
	id := writeGuest(t, dir, elf)
	c, err := New(Config{GuestsDir: dir, Profile: profile.Test()})
	require.NoError(t, err)
	require.True(t, c.profile.Sharded(), "the test profile should shard the trace")

	want, err := ProgramVK(ProverModeFull, profile.Test(), elf)
	require.NoError(t, err)
	for _, i := range []uint{0, 2} {
		proof, _, err := proveJob(c, Job{GuestProgramID: id, ShardIndexes: []uint{i}})
		require.NoError(t, err)
		assert.Equal(t, want, field.OctupletToBytes(proof.Commitments[zkcdriver.ProgramRound]),
			"shard %d should commit to the program VK computed from the ELF", i)
	}
}

// TestProgramVKDevModes checks that, in the modes without a PCS, the VK computed
// from the ELF is the one their results carry: derived from the Program ID in
// dev-zkvm and dev-partial, zero in dev-mock.
func TestProgramVKDevModes(t *testing.T) {
	elf, _ := minimal_elf.AllInOneElfProgram()
	dev := field.OctupletToBytes(devProgramVK(guests.ProgramID(elf)))
	for _, tc := range []struct {
		mode ProverMode
		want [32]byte
	}{
		{ProverModeDevMock, [32]byte{}},
		{ProverModeDevZkVM, dev},
		{ProverModeDevPartial, dev},
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			got, err := ProgramVK(tc.mode, profile.SystemProfile{}, elf)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// TestProgramVKErrors checks that ProgramVK returns an error, and no VK, for an
// unknown mode, an invalid profile, or an ELF that a prover would reject.
func TestProgramVKErrors(t *testing.T) {
	elf, _ := minimal_elf.AllInOneElfProgram()

	_, err := ProgramVK("unknown", profile.SystemProfile{}, elf)
	require.ErrorContains(t, err, "invalid prover mode")

	noShard := profile.Test()
	noShard.Shard = nil
	_, err = ProgramVK(ProverModeFull, noShard, elf)
	require.Error(t, err, "a full-mode profile without shard PCS options should be rejected")

	for _, mode := range []ProverMode{ProverModeFull, ProverModeDevZkVM, ProverModeDevPartial} {
		_, err := ProgramVK(mode, profile.Test(), []byte("not an ELF"))
		assert.Error(t, err, "%s: an ELF that cannot be parsed should be rejected", mode)
	}
}

// TestProgramVKBytes checks that the response VK has the layout the rollup guest
// reads: limb i in bytes 4i to 4i+4, big-endian and canonical.
func TestProgramVKBytes(t *testing.T) {
	c, err := New(Config{Mode: ProverModeDevPartial, GuestsDir: t.TempDir()})
	require.NoError(t, err)
	pub := make(wiop.PublicInput, len(c.sys.PublicInputs))
	for i := range pub {
		pub[i] = field.ElemFromBase(field.Element{})
	}
	var want [32]byte
	for i := range risc5.NumProgramVK {
		limb := uint32(0x7f000000 - i) // near the modulus, so a Montgomery form would differ
		var e field.Element
		e.SetUint64(uint64(limb))
		_, pos := c.sys.LookupPublicInputByTag(risc5.ProgramVKPI, i)
		pub[pos] = field.ElemFromBase(e)
		binary.BigEndian.PutUint32(want[4*i:], limb)
	}

	assert.Equal(t, want, c.programVK(pub), "the VK bytes should be the limbs, big-endian and canonical")
}

// TestProgramVKMisuse checks that the program VK registration and the
// public-input check reject an ill-defined system.
func TestProgramVKMisuse(t *testing.T) {
	binF, err := embedded.CompiledBinaryFile()
	require.NoError(t, err)
	binBytes, err := binF.MarshalBinary()
	require.NoError(t, err)

	newSys := func(settings zkcdriver.Settings) *wiop.System {
		sys := wiop.NewSystemf("program-vk-test")
		sys.NewRound()
		zkcdriver.NewZkCDriver(sys, settings, bytes.NewReader(binBytes))
		return sys
	}

	t.Run("trace in program round", func(t *testing.T) {
		sys := newSys(zkcdriver.Settings{})
		assert.Panics(t, func() { risc5.RegisterProgramVK(sys) })
	})

	// CheckPublicInputs catches a system on which RegisterPublicInputs was not
	// called.
	t.Run("missing registration", func(t *testing.T) {
		sys := newSys(zkcdriver.Settings{TraceRound: 1})
		require.NoError(t, compilers.CompileFull(sys,
			compilers.ConfigureMessageBus(messagebus.WithoutSharedRandomness()),
		))
		assert.Panics(t, func() { risc5.CheckPublicInputs(sys) })
	})
}

// TestDevProgramVK checks that the dev program VK reduces each limb of the
// Program ID into the field, as the guests read only canonical limbs, and
// differs per guest.
func TestDevProgramVK(t *testing.T) {
	var high [32]byte
	for i := range high {
		high[i] = 0xff
	}
	// 0xffffffff mod (2^31 - 2^24 + 1) = 0x01fffffd.
	want := bytes.Repeat([]byte{0x01, 0xff, 0xff, 0xfd}, 8)
	got := field.OctupletToBytes(devProgramVK(high))
	assert.Equal(t, want, got[:], "every limb above the modulus should be reduced")
	assert.NotEqual(t, devProgramVK([32]byte{31: 1}), devProgramVK([32]byte{31: 2}),
		"two Program IDs should give two VKs")
}
