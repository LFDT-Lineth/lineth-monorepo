package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	goethkzg "github.com/crate-crypto/go-eth-kzg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// specVectors is testdata/spec_vectors.json, computed by rollup_spec's own
// functions (testdata/generate.py). Each port must match it byte for byte:
// a port copied wrongly would otherwise make the contract test fail as if
// the contract were wrong, or pass with both sides wrong.
type specVectors struct {
	Fold []struct {
		Parent, ChunkHash, Result string
	} `json:"fold"`
	Calldata []struct {
		Calldata, ChunkHash string
	} `json:"calldata"`
	Blobs []struct {
		PayloadSize                              int
		BlobSha256, KZGCommitment, VersionedHash string
	} `json:"blobs"`
	ChainConfig struct {
		ChainID, BaseFee uint64
		Coinbase, L2MessageServiceAddress, Deposit, WithdrawalRequest,
		ConsolidationRequest, BuilderDepositRequest, BuilderExitRequest, Hash string
	} `json:"chainConfig"`
}

func readSpecVectors(t *testing.T) specVectors {
	t.Helper()
	raw, err := os.ReadFile("testdata/spec_vectors.json")
	require.NoError(t, err)
	var v specVectors
	require.NoError(t, json.Unmarshal(raw, &v))
	return v
}

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	require.NoError(t, err)
	return b
}

// vectorPayload is the payload generate.py builds for a blob vector.
func vectorPayload(size int) []byte {
	p := make([]byte, size)
	for i := range p {
		p[i] = byte(31*i + 7)
	}
	return p
}

func TestFoldMatchesSpec(t *testing.T) {
	for _, v := range readSpecVectors(t).Fold {
		got := foldDataRollingHash(hash32(unhex(t, v.Parent)), hash32(unhex(t, v.ChunkHash)))
		assert.Equal(t, v.Result, hex.EncodeToString(got[:]))
	}
}

func TestCalldataChunkHashMatchesSpec(t *testing.T) {
	for _, v := range readSpecVectors(t).Calldata {
		got := calldataChunkHash(unhex(t, v.Calldata))
		assert.Equal(t, v.ChunkHash, hex.EncodeToString(got[:]))
	}
}

// The packed blob, its KZG commitment and its versioned hash (what
// blobhash(i) returns) must be the spec's, at the payload sizes where
// packing has edges: one byte, around a 254-bit element, a full blob.
func TestBlobMatchesSpec(t *testing.T) {
	kzg, err := goethkzg.NewContext4096Secure()
	require.NoError(t, err)
	for _, v := range readSpecVectors(t).Blobs {
		blob, err := packBlobPayload(vectorPayload(v.PayloadSize))
		require.NoError(t, err, "payload size %d", v.PayloadSize)
		sum := sha256.Sum256(blob[:])
		assert.Equal(t, v.BlobSha256, hex.EncodeToString(sum[:]), "blob, payload size %d", v.PayloadSize)

		commitment, err := kzg.BlobToKZGCommitment(blob, 1)
		require.NoError(t, err)
		assert.Equal(t, v.KZGCommitment, hex.EncodeToString(commitment[:]), "commitment, payload size %d", v.PayloadSize)
		vh := versionedHash(commitment)
		assert.Equal(t, v.VersionedHash, hex.EncodeToString(vh[:]), "versioned hash, payload size %d", v.PayloadSize)
	}
}

func TestChainConfigHashMatchesSpec(t *testing.T) {
	v := readSpecVectors(t).ChainConfig
	addr := func(s string) address { return address(unhex(t, s)) }
	c := ChainConfig{
		ChainID: v.ChainID, BaseFee: v.BaseFee,
		Coinbase: addr(v.Coinbase), L2MessageService: addr(v.L2MessageServiceAddress),
		Deposit: addr(v.Deposit), WithdrawalRequest: addr(v.WithdrawalRequest),
		ConsolidationRequest: addr(v.ConsolidationRequest), BuilderDepositRequest: addr(v.BuilderDepositRequest),
		BuilderExitRequest: addr(v.BuilderExitRequest),
	}
	got := c.hash()
	assert.Equal(t, v.Hash, hex.EncodeToString(got[:]))
}
