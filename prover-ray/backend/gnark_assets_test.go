package backend

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/profile"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets/gnark"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	minimal_elf "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/minimal-elf"
	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark/backend/plonk"
	"github.com/consensys/gnark/frontend"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNew_RejectsPartialGnarkAssets(t *testing.T) {
	ccs, pk, _, err := devmode.GnarkSetup()
	require.NoError(t, err)

	dir := t.TempDir()
	_, err = New(Config{Mode: ProverModeDevMock, GuestsDir: dir, GnarkAssets: &GnarkAssets{CCS: ccs}})
	require.ErrorContains(t, err, "both CCS and PK")

	_, err = New(Config{Mode: ProverModeDevMock, GuestsDir: dir, GnarkAssets: &GnarkAssets{PK: pk}})
	require.ErrorContains(t, err, "both CCS and PK")
}

func TestDevmodeProof_WithLoadedGnarkAssets(t *testing.T) {
	ccs, pk, vk, err := devmode.GnarkSetup()
	require.NoError(t, err)

	// Persist and reload from disk to prove from deserialized files.
	dir := t.TempDir()
	ccsPath := filepath.Join(dir, "dev-partial_gnark.ccs")
	pkPath := filepath.Join(dir, "dev-partial_gnark.pk")
	ccsHash, err := gnark.WriteCircuit(ccsPath, ccs)
	require.NoError(t, err)
	pkHash, err := gnark.WriteProvingKey(pkPath, pk)
	require.NoError(t, err)

	loadedCCS, err := gnark.ReadCircuit(ccsPath, ccsHash)
	require.NoError(t, err)
	loadedPK, err := gnark.ReadProvingKey(pkPath, pkHash)
	require.NoError(t, err)

	pub := make(wiop.PublicInput, devmode.NumPublicInputs)
	for i := range pub {
		pub[i] = field.ElemFromBase(field.NewElement(uint64(i + 1)))
	}

	// Prove via GnarkProveWithKeys and verify against the original VK.
	proof, err := devmode.GnarkProveWithKeys(loadedCCS, loadedPK, pub)
	require.NoError(t, err)
	w, err := frontend.NewWitness(devmode.NewGnarkAssignment(pub), ecc.BN254.ScalarField(), frontend.PublicOnly())
	require.NoError(t, err)
	require.NoError(t, plonk.Verify(proof, vk, w))

	// Same path through devmodeProof returns non-empty Solidity-encoded bytes.
	encoded, err := devmodeProof(ProofTypeRollupAggregation, pub, &GnarkAssets{CCS: loadedCCS, PK: loadedPK})
	require.NoError(t, err)
	assert.NotEmpty(t, encoded)
}

func TestProveFull_AggregationRequiresGnarkAssets(t *testing.T) {
	dir := t.TempDir()
	elf, _ := minimal_elf.AllInOneElfProgram()
	id := writeGuest(t, dir, elf)
	c, err := New(Config{
		Mode:      ProverModeFull,
		GuestsDir: dir,
		Profile:   profile.Test(),
	})
	require.NoError(t, err)

	res := c.Prove(context.Background(), Job{
		ID:             "agg-no-assets",
		Type:           ProofTypeRollupAggregation,
		GuestProgramID: id,
	})
	assert.Equal(t, ResultStatusFailed, res.Status)
	require.ErrorContains(t, res.Err, "assets_dir")
}
