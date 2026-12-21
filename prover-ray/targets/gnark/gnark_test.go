package gnark_test

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets/gnark"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark-crypto/ecc/bn254/kzg"
	"github.com/consensys/gnark/backend/plonk"
	"github.com/consensys/gnark/constraint"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/scs"
	"github.com/consensys/gnark/test/unsafekzg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newSystem builds the devmode system, a stand-in for the recursion root,
// without column elision, which the in-circuit verifier does not support.
func newSystem(t *testing.T) *wiop.System {
	t.Helper()
	sys, err := devmode.NewSystem(compilers.ConfigurePCS(
		pcs.WithFRINumQueries(1),
		pcs.WithOptimalMerkleCap(),
	))
	require.NoError(t, err)
	return sys
}

// newProof returns a devmode wiop proof of sys.
func newProof(t *testing.T, sys *wiop.System) (wiop.Proof, wiop.PublicInput) {
	t.Helper()
	in := make(wiop.PublicInput, devmode.NumPublicInputs)
	for i := range in {
		in[i] = field.ElemFromBase(field.NewElement(uint64(i)))
	}
	proof, pub, err := devmode.Prove(sys, in)
	require.NoError(t, err)
	return proof, pub
}

// newSRS returns an unsafe test SRS for ccs.
func newSRS(t *testing.T, ccs constraint.ConstraintSystem) (*kzg.SRS, *kzg.SRS) {
	t.Helper()
	// Test only: unsafekzg's toxic waste is known, so its SRS can forge proofs.
	srs, srsLagrange, err := unsafekzg.NewSRS(ccs, unsafekzg.WithToxicSeed([]byte("targets/gnark test")))
	require.NoError(t, err)
	return srs.(*kzg.SRS), srsLagrange.(*kzg.SRS)
}

// packed returns the two public inputs of the wrapper proof of pub.
func packed(sys *wiop.System, pub wiop.PublicInput) (guestOutput, programVK *big.Int) {
	vk := risc5.GetProgramVK(sys, pub)
	return wiop.PackBigEndian(risc5.GetGuestPublicOutputs(sys, pub), wiop.GuestOutputBitsPerCell),
		wiop.PackBigEndian(vk[:], wiop.ProgramVKBitsPerCell)
}

// TestWrapper sets the wrapper up, proves an honest wiop proof, and checks the
// proof against its statement and against changed ones.
func TestWrapper(t *testing.T) {
	if testing.Short() {
		t.Skip("PLONK setup and proving")
	}
	sys := newSystem(t)
	ccs, err := gnark.Compile(sys)
	require.NoError(t, err)
	srs, srsLagrange := newSRS(t, ccs)
	w, err := gnark.Setup(sys, ccs, srs, srsLagrange)
	require.NoError(t, err)

	proof, pub := newProof(t, sys)
	plonkProof, err := w.Prove(proof, pub)
	require.NoError(t, err, "an honest wiop proof must be provable")
	guestOutput, programVK := packed(sys, pub)
	require.NoError(t, gnark.Verify(w.VerifyingKey(), plonkProof, guestOutput, programVK),
		"the proof must verify under its own statement")

	t.Run("changed-statement", func(t *testing.T) {
		one := big.NewInt(1)
		for name, statement := range map[string][2]*big.Int{
			"guest-output": {new(big.Int).Add(guestOutput, one), programVK},
			"program-vk":   {guestOutput, new(big.Int).Add(programVK, one)},
		} {
			assert.ErrorContains(t, gnark.Verify(w.VerifyingKey(), plonkProof, statement[0], statement[1]),
				"algebraic relation does not hold",
				"a changed %s must be rejected", name)
		}
	})

	t.Run("solidity", func(t *testing.T) {
		encoded, err := gnark.EncodeSolidity(plonkProof)
		require.NoError(t, err)
		assert.NotEmpty(t, encoded, "the Solidity encoding must not be empty")
	})

	t.Run("assets-round-trip", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, w.WriteAssets(dir))

		verifier, err := os.ReadFile(filepath.Join(dir, gnark.VerifierFile))
		require.NoError(t, err)
		assert.Contains(t, string(verifier), "contract PlonkVerifier",
			"the Solidity verifier must be written")

		loaded, err := gnark.LoadAssets(sys, dir)
		require.NoError(t, err)
		vk, err := gnark.LoadVerifyingKey(dir)
		require.NoError(t, err)

		loadedProof, err := loaded.Prove(proof, pub)
		require.NoError(t, err, "the loaded assets must prove")
		require.NoError(t, gnark.Verify(vk, loadedProof, guestOutput, programVK),
			"a proof from the loaded assets must verify under the stored verifying key")
	})
}

// tinyCircuit is a small circuit to size the SRS. Its chain of
// multiplications keeps the Lagrange SRS a few points long, so that the bit
// reversal in the Lagrange check is not the identity.
type tinyCircuit struct {
	X frontend.Variable `gnark:",public"`
}

func (c *tinyCircuit) Define(api frontend.API) error {
	y := c.X
	for range 8 {
		y = api.Mul(y, c.X)
	}
	api.AssertIsEqual(y, c.X)
	return nil
}

// TestLoadSRS writes a test SRS in the dump format and checks it reads back,
// with the Lagrange SRS read from its file or computed from the canonical one.
func TestLoadSRS(t *testing.T) {
	ccs, err := frontend.Compile(ecc.BN254.ScalarField(), scs.NewBuilder, &tinyCircuit{})
	require.NoError(t, err)
	_, sizeLagrange := plonk.SRSSize(ccs)
	// Below 4 points, bit reversal is the identity and an ordering bug in the
	// Lagrange check would go unnoticed.
	require.GreaterOrEqual(t, sizeLagrange, 4, "the test circuit is too small")
	srs, srsLagrange := newSRS(t, ccs)

	dir := t.TempDir()
	canonicalPath := filepath.Join(dir, "canonical")
	lagrangePath := filepath.Join(dir, "lagrange")
	writeDump(t, canonicalPath, srs)
	writeDump(t, lagrangePath, srsLagrange)

	t.Run("both-files", func(t *testing.T) {
		gotCanonical, gotLagrange, err := gnark.LoadSRS(ccs, canonicalPath, lagrangePath)
		require.NoError(t, err)
		sizeCanonical, _ := plonk.SRSSize(ccs)
		assert.Equal(t, srs.Pk.G1[:sizeCanonical], gotCanonical.Pk.G1, "canonical points")
		assert.Equal(t, srs.Vk, gotCanonical.Vk, "canonical verifying key")
		assert.Equal(t, srsLagrange.Pk.G1, gotLagrange.Pk.G1, "Lagrange points")
	})

	t.Run("computed-lagrange", func(t *testing.T) {
		_, gotLagrange, err := gnark.LoadSRS(ccs, canonicalPath, "")
		require.NoError(t, err)
		assert.Equal(t, srsLagrange.Pk.G1, gotLagrange.Pk.G1,
			"the computed Lagrange SRS must match the one from the file")
	})

	t.Run("wrong-lagrange-size", func(t *testing.T) {
		// The canonical SRS is larger than the Lagrange one ccs needs.
		_, _, err := gnark.LoadSRS(ccs, canonicalPath, canonicalPath)
		_, sizeLagrange := plonk.SRSSize(ccs)
		assert.EqualError(t, err,
			fmt.Sprintf("gnark: Lagrange SRS %q has more than %d points", canonicalPath, sizeLagrange),
			"a Lagrange SRS of the wrong size must be rejected")
	})

	t.Run("tampered-lagrange", func(t *testing.T) {
		// Swap two points of a copy: unsafekzg caches and shares its SRS.
		tampered := &kzg.SRS{Vk: srsLagrange.Vk}
		tampered.Pk.G1 = slices.Clone(srsLagrange.Pk.G1)
		tampered.Pk.G1[0], tampered.Pk.G1[1] = tampered.Pk.G1[1], tampered.Pk.G1[0]
		tamperedPath := filepath.Join(dir, "tampered")
		writeDump(t, tamperedPath, tampered)

		_, _, err := gnark.LoadSRS(ccs, canonicalPath, tamperedPath)
		assert.EqualError(t, err,
			fmt.Sprintf("gnark: Lagrange SRS %q: not the Lagrange form of the canonical SRS", tamperedPath),
			"a Lagrange SRS that does not match the canonical one must be rejected")
	})

	t.Run("missing-file", func(t *testing.T) {
		missing := filepath.Join(dir, "nope")
		_, _, err := gnark.LoadSRS(ccs, missing, "")
		require.ErrorIs(t, err, os.ErrNotExist, "a missing SRS file must be reported as not existing")
		assert.ErrorContains(t, err, fmt.Sprintf("gnark: opening %q", missing), "the error must name the file")
	})
}

// writeDump writes srs to path in the dump format.
func writeDump(t *testing.T, path string, srs *kzg.SRS) {
	t.Helper()
	f, err := os.Create(path)
	require.NoError(t, err)
	require.NoError(t, srs.WriteDump(f))
	require.NoError(t, f.Close())
}

// TestLoadAssets_Missing checks that a directory without assets is reported.
func TestLoadAssets_Missing(t *testing.T) {
	dir := t.TempDir()
	_, err := gnark.LoadAssets(newSystem(t), dir)
	require.ErrorIs(t, err, os.ErrNotExist, "a missing circuit file must be reported as not existing")
	require.ErrorContains(t, err, fmt.Sprintf("gnark: opening %q", filepath.Join(dir, gnark.CircuitFile)),
		"the error must name the circuit file")

	_, err = gnark.LoadVerifyingKey(dir)
	require.ErrorIs(t, err, os.ErrNotExist, "a missing verifying key must be reported as not existing")
	assert.ErrorContains(t, err, fmt.Sprintf("gnark: opening %q", filepath.Join(dir, gnark.VerifyingKeyFile)),
		"the error must name the verifying-key file")
}

// TestEncodeSolidity_WrongCurve checks that a proof over another curve is
// rejected.
func TestEncodeSolidity_WrongCurve(t *testing.T) {
	proof := plonk.NewProof(ecc.BLS12_381)
	_, err := gnark.EncodeSolidity(proof)
	assert.EqualError(t, err,
		fmt.Sprintf("gnark: EncodeSolidity: got a %T, want a BN254 PLONK proof", proof),
		"a non-BN254 proof must be rejected")
}

// TestStreamingAssetIO checks that path-based writers return the exact file
// SHA-256 and that path-based readers verify hashes in a single pass,
// including catching trailing bytes and corrupted files by filename.
func TestStreamingAssetIO(t *testing.T) {
	ccs, pk, vk, err := devmode.GnarkSetup()
	require.NoError(t, err)

	dir := t.TempDir()
	ccsPath := filepath.Join(dir, "dev-partial_gnark.ccs")
	pkPath := filepath.Join(dir, "dev-partial_gnark.pk")
	vkPath := filepath.Join(dir, "dev-partial_gnark.vk")
	solPath := filepath.Join(dir, "dev-partial_gnark_verifier.sol")

	ccsHash, err := gnark.WriteCircuit(ccsPath, ccs)
	require.NoError(t, err)
	pkHash, err := gnark.WriteProvingKey(pkPath, pk)
	require.NoError(t, err)
	vkHash, err := gnark.WriteVerifyingKey(vkPath, vk)
	require.NoError(t, err)
	solHash, err := gnark.WriteSolidityVerifier(solPath, vk)
	require.NoError(t, err)

	for _, tc := range []struct {
		path string
		want string
	}{
		{ccsPath, ccsHash},
		{pkPath, pkHash},
		{vkPath, vkHash},
		{solPath, solHash},
	} {
		raw, err := os.ReadFile(tc.path)
		require.NoError(t, err)
		sum := sha256.Sum256(raw)
		assert.Equal(t, tc.want, hex.EncodeToString(sum[:]), "streaming hash must match file contents for %s", tc.path)
	}

	gotCCS, err := gnark.ReadCircuit(ccsPath, ccsHash)
	require.NoError(t, err)
	assert.Equal(t, ccs.GetNbConstraints(), gotCCS.GetNbConstraints())

	_, err = gnark.ReadProvingKey(pkPath, pkHash)
	require.NoError(t, err)

	_, err = gnark.ReadVerifyingKey(vkPath, vkHash)
	require.NoError(t, err)

	t.Run("hash mismatch on wrong expected digest", func(t *testing.T) {
		_, err := gnark.ReadCircuit(ccsPath, "0000")
		require.ErrorContains(t, err, "sha256 mismatch")
		require.ErrorContains(t, err, ccsPath)
	})

	t.Run("hash mismatch catches trailing bytes", func(t *testing.T) {
		tamperedPath := filepath.Join(dir, "trailing.vk")
		raw, err := os.ReadFile(vkPath)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(tamperedPath, append(raw, 0x42), 0o600)) //nolint:gosec // G703: test-controlled path

		_, err = gnark.ReadVerifyingKey(tamperedPath, vkHash)
		require.ErrorContains(t, err, "sha256 mismatch")
		require.ErrorContains(t, err, tamperedPath)
	})

	t.Run("hash mismatch reported even when file is truncated", func(t *testing.T) {
		corruptPath := filepath.Join(dir, "corrupt.pk")
		require.NoError(t, os.WriteFile(corruptPath, []byte("corrupt"), 0o600))

		_, err := gnark.ReadProvingKey(corruptPath, pkHash)
		require.ErrorContains(t, err, "sha256 mismatch")
		require.ErrorContains(t, err, corruptPath)
	})

	t.Run("VerifyFileSHA256", func(t *testing.T) {
		require.NoError(t, gnark.VerifyFileSHA256(ccsPath, ccsHash))
		require.NoError(t, gnark.VerifyFileSHA256(ccsPath, fmt.Sprintf("%X", mustDecodeHex(t, ccsHash))))

		err := gnark.VerifyFileSHA256(ccsPath, "0000000000000000000000000000000000000000000000000000000000000000")
		require.ErrorContains(t, err, "sha256 mismatch")
		require.ErrorContains(t, err, ccsPath)

		err = gnark.VerifyFileSHA256(ccsPath, "not-hex")
		require.ErrorContains(t, err, "invalid sha256 hex")

		missing := filepath.Join(dir, "missing.bin")
		err = gnark.VerifyFileSHA256(missing, ccsHash)
		require.ErrorContains(t, err, missing)
	})
}

func mustDecodeHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	require.NoError(t, err)
	return b
}

// TestSetup_Deterministic checks that PLONK setup on a pinned SRS produces
// byte-identical .ccs, .pk, .vk and Solidity verifier files across runs, both
// when a Lagrange SRS file is supplied and when it is derived from the
// canonical SRS.
func TestSetup_Deterministic(t *testing.T) {
	ccs0, err := frontend.Compile(ecc.BN254.ScalarField(), scs.NewBuilder, &tinyCircuit{})
	require.NoError(t, err)
	srs, srsLagrange := newSRS(t, ccs0)

	srsDir := t.TempDir()
	canonicalPath := filepath.Join(srsDir, "canonical.srs")
	lagrangePath := filepath.Join(srsDir, "lagrange.srs")
	writeDump(t, canonicalPath, srs)
	writeDump(t, lagrangePath, srsLagrange)

	runOnce := func(outDir, lagPath string) map[string][]byte {
		ccs, err := frontend.Compile(ecc.BN254.ScalarField(), scs.NewBuilder, &tinyCircuit{})
		require.NoError(t, err)
		can, lag, err := gnark.LoadSRS(ccs, canonicalPath, lagPath)
		require.NoError(t, err)
		pk, vk, err := plonk.Setup(ccs, can, lag)
		require.NoError(t, err)

		files := map[string]string{
			"circuit.ccs":  filepath.Join(outDir, "circuit.ccs"),
			"proving.pk":   filepath.Join(outDir, "proving.pk"),
			"verifying.vk": filepath.Join(outDir, "verifying.vk"),
			"verifier.sol": filepath.Join(outDir, "verifier.sol"),
		}
		_, err = gnark.WriteCircuit(files["circuit.ccs"], ccs)
		require.NoError(t, err)
		_, err = gnark.WriteProvingKey(files["proving.pk"], pk)
		require.NoError(t, err)
		_, err = gnark.WriteVerifyingKey(files["verifying.vk"], vk)
		require.NoError(t, err)
		_, err = gnark.WriteSolidityVerifier(files["verifier.sol"], vk)
		require.NoError(t, err)

		got := make(map[string][]byte, len(files))
		for name, path := range files {
			b, err := os.ReadFile(path)
			require.NoError(t, err)
			got[name] = b
		}
		return got
	}

	bothA := runOnce(t.TempDir(), lagrangePath)
	bothB := runOnce(t.TempDir(), lagrangePath)
	derivedA := runOnce(t.TempDir(), "")
	derivedB := runOnce(t.TempDir(), "")

	for name := range bothA {
		assert.Equal(t, bothA[name], bothB[name], "%s must be byte-identical across runs (canonical+lagrange)", name)
		assert.Equal(t, derivedA[name], derivedB[name], "%s must be byte-identical across runs (derived lagrange)", name)
		assert.Equal(t, bothA[name], derivedA[name], "%s must match between supplied and derived Lagrange SRS", name)
	}
	assert.Contains(t, string(bothA["verifier.sol"]), "contract PlonkVerifier")
}
