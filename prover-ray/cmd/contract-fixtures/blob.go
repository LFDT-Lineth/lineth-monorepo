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

// The blob data-availability encoding of rollup_spec rollup.py: a payload and
// a 0xff terminal fill 4096 elements of 254 bits each, so every 32-byte blob
// word stays below the BLS12-381 scalar modulus.
const (
	blobElements          = 4096
	packingBitsPerElement = 254
	blobPayloadCapacity   = blobElements*packingBitsPerElement/8 - 1
	blobPayloadTerminal   = 0xff
)

// blobChunk is one posted blob: the payload it carries, the physical blob a
// blob transaction sends, its KZG data, and the versioned hash the contract
// folds into the data rolling hash.
type blobChunk struct {
	// Payload is the data the guest reads back with unpack_blob_payload.
	Payload hexBytes `json:"payload"`
	// Blob is pack_blob_payload(Payload): all 131072 bytes.
	Blob          hexBytes `json:"blob"`
	KZGCommitment hexBytes `json:"kzgCommitment"`
	KZGProof      hexBytes `json:"kzgProof"`
	VersionedHash hash32   `json:"versionedHash"`
}

type hexBytes []byte

func (b hexBytes) MarshalJSON() ([]byte, error) { return json.Marshal(hexOf(b)) }

// newBlobChunk packs size random payload bytes into a blob and computes the
// KZG data a blob transaction carries.
func newBlobChunk(ctx *goethkzg.Context, rng *rand.Rand, size int) (blobChunk, error) {
	payload := make([]byte, size)
	rng.Read(payload)
	blob, err := packBlobPayload(payload)
	if err != nil {
		return blobChunk{}, err
	}
	commitment, err := ctx.BlobToKZGCommitment(blob, 1)
	if err != nil {
		return blobChunk{}, fmt.Errorf("blob commitment: %w", err)
	}
	proof, err := ctx.ComputeBlobKZGProof(blob, commitment, 1)
	if err != nil {
		return blobChunk{}, fmt.Errorf("blob proof: %w", err)
	}
	return blobChunk{
		Payload:       payload,
		Blob:          hexBytes(blob[:]),
		KZGCommitment: hexBytes(commitment[:]),
		KZGProof:      hexBytes(proof[:]),
		VersionedHash: versionedHash(commitment[:]),
	}, nil
}

// packBlobPayload is rollup_spec rollup.pack_blob_payload. The payload and its
// 0xff terminal are read as one big-endian bit string and cut into 254-bit
// elements; element i fills the low 254 bits of blob word i. The bits after
// the terminal are zero.
func packBlobPayload(payload []byte) (*goethkzg.Blob, error) {
	if len(payload) == 0 || len(payload) > blobPayloadCapacity {
		return nil, fmt.Errorf("blob payload size %d not in [1, %d]",
			len(payload), blobPayloadCapacity)
	}
	stream := append(append([]byte{}, payload...), blobPayloadTerminal)
	var blob goethkzg.Blob
	const wordBits = 8 * goethkzg.SerializedScalarSize
	for k := 0; k < 8*len(stream); k++ {
		if stream[k/8]>>(7-k%8)&1 == 0 {
			continue
		}
		element, j := k/packingBitsPerElement, k%packingBitsPerElement
		bit := element*wordBits + wordBits - packingBitsPerElement + j
		blob[bit/8] |= 1 << (7 - bit%8)
	}
	return &blob, nil
}

func versionedHash(commitment []byte) hash32 {
	h := hash32(sha256.Sum256(commitment))
	h[0] = blobVersionedHashVersion
	return h
}
