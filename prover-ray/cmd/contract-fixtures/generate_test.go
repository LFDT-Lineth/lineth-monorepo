package main

import (
	"crypto/sha256"
	"encoding/json"
	"math/big"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark/backend/plonk"
	"github.com/consensys/gnark/frontend"
	goethkzg "github.com/crate-crypto/go-eth-kzg"
	"github.com/stretchr/testify/require"
)

const singleBlobScenario = "scenarios/blob-single-finalization.json"

func generateScenario(t *testing.T, path string) (Scenario, []Fixture) {
	t.Helper()
	s, err := readScenario(path)
	require.NoError(t, err)
	fixtures, err := generate(s)
	require.NoError(t, err)
	return s, fixtures
}

// TestSubmissionMatchesWhatL1Computes replays the contract's submitBlobs
// check on the fixture: blobhash(i) is 0x01 || sha256(commitment)[1:], the
// commitment is the blob's (its KZG proof verifies against the blob, which
// is the payload packed as the spec packs it), and folding the blob hashes into the parent data rolling hash
// gives the claimed end value. A test that loads this fixture can only pass
// if the contract folds the same way.
func TestSubmissionMatchesWhatL1Computes(t *testing.T) {
	s, fixtures := generateScenario(t, singleBlobScenario)
	sub, ok := fixtures[0].Body.(Submission)
	require.True(t, ok, "step 0 must be a submission")
	require.Equal(t, s.Start.DataRollingHash, sub.ParentDataRollingHash)

	kzg, err := goethkzg.NewContext4096Secure()
	require.NoError(t, err)
	folded := sub.ParentDataRollingHash
	for i, b := range sub.Blobs {
		digest := sha256.Sum256(b.KZGCommitment)
		require.Equal(t, byte(0x01), b.VersionedHash[0], "blob %d: version byte", i)
		require.Equal(t, digest[1:], b.VersionedHash[1:], "blob %d: versioned hash", i)

		packed, err := packBlobPayload(b.Payload)
		require.NoError(t, err)
		require.Equal(t, packed[:], []byte(b.Blob), "blob %d: packing", i)
		var blob goethkzg.Blob
		copy(blob[:], b.Blob)
		require.NoError(t, kzg.VerifyBlobKZGProof(&blob,
			goethkzg.KZGCommitment(b.KZGCommitment), goethkzg.KZGProof(b.KZGProof)),
			"blob %d: KZG proof", i)

		folded = keccak256(folded[:], b.VersionedHash[:])
	}
	require.Equal(t, sub.EndDataRollingHash, folded)
}

// TestFinalizationProofBindsTheL1PublicInputs checks the one thing the L1
// verifier decides: the proof verifies for exactly the two numbers L1 passes
// (the public-input hash and the aggregation program VK, reduced mod r), and
// fails for any other public-input hash. It also checks continuity with the
// submission: the finalization covers the data the submission anchored.
func TestFinalizationProofBindsTheL1PublicInputs(t *testing.T) {
	s, fixtures := generateScenario(t, singleBlobScenario)
	sub := fixtures[0].Body.(Submission)
	fin, ok := fixtures[1].Body.(Finalization)
	require.True(t, ok, "step 1 must be a finalization")

	pis := fin.ProverResponse.PublicInputs
	require.Equal(t, hexOf(s.Start.DataRollingHash[:]), pis.ParentDataRollingHash)
	require.Equal(t, hexOf(sub.EndDataRollingHash[:]), pis.EndDataRollingHash)
	chainConfigHash := s.ChainConfig.hash()
	require.Equal(t, hexOf(chainConfigHash[:]), pis.DynamicChainConfigHash)

	_, _, vk, err := devmode.GnarkSetup()
	require.NoError(t, err)
	verify := func(inputs [2]string) error {
		var a devmode.GnarkCircuit
		a.GuestOutput, a.ProgramVK = inputs[0], inputs[1]
		w, err := frontend.NewWitness(&a, ecc.BN254.ScalarField(), frontend.PublicOnly())
		require.NoError(t, err)
		return plonk.Verify(fin.proof, vk, w)
	}
	require.Equal(t, snarkPublicInputs(fin.PublicInputHash, s.AggregationProgramVK), fin.SnarkPublicInputs)
	require.NoError(t, verify(fin.SnarkPublicInputs))

	tampered := fin.SnarkPublicInputs
	n, _ := new(big.Int).SetString(tampered[0], 10)
	tampered[0] = n.Add(n, big.NewInt(1)).String()
	require.Error(t, verify(tampered), "the proof must not verify for another public-input hash")
}

// TestFixturesAreReproducible checks that two runs give the same fixtures
// apart from the proof bytes, which PLONK randomizes. Stable fixtures are
// what let a reviewer see, in a diff, that only intended values changed.
func TestFixturesAreReproducible(t *testing.T) {
	_, first := generateScenario(t, singleBlobScenario)
	_, second := generateScenario(t, singleBlobScenario)
	require.Len(t, second, len(first))
	for i := range first {
		a, b := withoutProof(t, first[i].Body), withoutProof(t, second[i].Body)
		require.JSONEq(t, a, b, "fixture %s", first[i].Name)
	}
}

func withoutProof(t *testing.T, body any) string {
	t.Helper()
	if fin, ok := body.(Finalization); ok {
		fin.ProverResponse.ProofHex = ""
		body = fin
	}
	b, err := json.Marshal(body)
	require.NoError(t, err)
	return string(b)
}

// TestFinalizeRejectsOffsetsL1Rejects stops a scenario from producing a
// finalization that L1 finalize_rollup would revert on before the proof is
// even checked: offsets must be strictly increasing in [1, blocks].
func TestFinalizeRejectsOffsetsL1Rejects(t *testing.T) {
	for _, offsets := range [][]uint16{{0}, {3, 3}, {5, 2}, {47}} {
		s, err := readScenario(singleBlobScenario)
		require.NoError(t, err)
		s.Steps[1].Finalize.MessagingBlocksOffsets = offsets
		_, err = generate(s)
		require.Error(t, err, "offsets %v", offsets)
	}
}
