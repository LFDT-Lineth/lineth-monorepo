package main

import (
	"crypto/sha256"
	"fmt"

	goethkzg "github.com/crate-crypto/go-eth-kzg"
	"golang.org/x/crypto/sha3"
)

// The blob encoding of rollup_spec rollup.py: a payload and a 0xff terminal,
// read as one big-endian bit string, fill 4096 elements of 254 bits, so every
// 32-byte blob word stays below the BLS12-381 scalar modulus.
const (
	packingBitsPerElement = 254
	blobPayloadTerminal   = 0xff
)

// packBlobPayload is rollup_spec rollup.pack_blob_payload: element i of the
// bit string fills the low 254 bits of blob word i; the bits after the
// terminal are zero.
func packBlobPayload(payload []byte) (*goethkzg.Blob, error) {
	if len(payload) == 0 || len(payload) > blobPayloadCapacity {
		return nil, fmt.Errorf("blob payload size %d not in [1, %d]", len(payload), blobPayloadCapacity)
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

// versionedHash is EIP-4844 kzg_to_versioned_hash: 0x01, then the sha256 of
// the KZG commitment without its first byte. It is what blobhash(i) returns
// on L1, and the chunk hash the contract folds for a blob.
func versionedHash(commitment goethkzg.KZGCommitment) hash32 {
	h := hash32(sha256.Sum256(commitment[:]))
	h[0] = 0x01
	return h
}

// calldataChunkHash is the chunk hash of a calldata submission: keccak256 of
// its bytes (rollup_spec rollup._verified_chunk_payload).
func calldataChunkHash(calldata []byte) hash32 { return keccak256(calldata) }

// foldDataRollingHash is rollup_spec rollup.DataRollingHashWitness.hash, the
// step the contract applies per chunk: keccak256(parent || chunkHash).
func foldDataRollingHash(parent, chunkHash hash32) hash32 {
	return keccak256(parent[:], chunkHash[:])
}

func keccak256(parts ...[]byte) hash32 {
	h := sha3.NewLegacyKeccak256()
	for _, p := range parts {
		h.Write(p)
	}
	return hash32(h.Sum(nil))
}
