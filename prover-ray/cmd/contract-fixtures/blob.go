package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/rand"

	goethkzg "github.com/crate-crypto/go-eth-kzg"
)

// blobVersionedHashVersion is the version byte EIP-4844 puts in front of the
// truncated sha256 of a KZG commitment; the result is what `blobhash(i)`
// returns on L1.
const blobVersionedHashVersion = 0x01

// blobChunk is one posted blob: its payload, the KZG data a blob transaction
// carries, and the versioned hash the contract folds into the data rolling
// hash.
type blobChunk struct {
	// Payload is the start of the blob; the rest of the blob is zero.
	Payload       hexBytes `json:"payload"`
	KZGCommitment hexBytes `json:"kzgCommitment"`
	KZGProof      hexBytes `json:"kzgProof"`
	VersionedHash hash32   `json:"versionedHash"`
}

type hexBytes []byte

func (b hexBytes) MarshalJSON() ([]byte, error) { return json.Marshal(hexOf(b)) }

// newBlobChunk makes a blob whose first size bytes are random. The first byte
// of every 32-byte word is zero, so each word is a canonical BLS12-381
// scalar, as a blob requires.
func newBlobChunk(ctx *goethkzg.Context, rng *rand.Rand, size int) (blobChunk, error) {
	var blob goethkzg.Blob
	if size <= 0 || size > len(blob) {
		return blobChunk{}, fmt.Errorf("blob payload size %d not in [1, %d]", size, len(blob))
	}
	rng.Read(blob[:size])
	for i := 0; i < size; i += goethkzg.SerializedScalarSize {
		blob[i] = 0
	}
	commitment, err := ctx.BlobToKZGCommitment(&blob, 1)
	if err != nil {
		return blobChunk{}, fmt.Errorf("blob commitment: %w", err)
	}
	proof, err := ctx.ComputeBlobKZGProof(&blob, commitment, 1)
	if err != nil {
		return blobChunk{}, fmt.Errorf("blob proof: %w", err)
	}
	return blobChunk{
		Payload:       hexBytes(blob[:size]),
		KZGCommitment: hexBytes(commitment[:]),
		KZGProof:      hexBytes(proof[:]),
		VersionedHash: versionedHash(commitment[:]),
	}, nil
}

func versionedHash(commitment []byte) hash32 {
	h := hash32(sha256.Sum256(commitment))
	h[0] = blobVersionedHashVersion
	return h
}
