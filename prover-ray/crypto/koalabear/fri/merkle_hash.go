package fri

import (
	"fmt"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/poseidon2"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/circuit"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
)

// MerkleHash selects the hash function of the Merkle trees: the commitment
// trees, the FRI layer trees and their openings. Digests are octuplets either
// way, so it changes no type.
//
// The Fiat-Shamir transcript is not affected: it keeps KoalaBear Poseidon2,
// and absorbs the roots as octuplets in both modes.
type MerkleHash uint8

const (
	// MerkleHashKoalaBear is KoalaBear Poseidon2 (width 16): MDHasher for the
	// leaves, Compress for the nodes. It is the default and the only mode with
	// the batched (SIMD) hashing paths.
	MerkleHashKoalaBear MerkleHash = iota
	// MerkleHashBLSPacked hashes with BLS12-381 Poseidon2 on KoalaBear elements
	// packed 8 per BLS12-381 element: [poseidon2.BLSOctupletMDHasher] for the
	// leaves and [poseidon2.BLSCompressOctuplet] for the nodes, digests encoded
	// as octuplets by [poseidon2.BLSDigestToOctuplet]. It is meant for the last
	// recursion layer, whose proof is verified in a BLS12-381 gnark circuit, where
	// it is much cheaper than emulating KoalaBear Poseidon2. Natively it is
	// slower and has no batched path.
	MerkleHashBLSPacked

	// merkleHashLast is one past the last valid Merkle hash. New modes go
	// before it, so [MerkleHash.Validate] needs no change.
	merkleHashLast
)

// leafHasher is the leaf hashing interface shared by both modes. Its write
// methods take values, not slices: a slice (or variadic) argument passed
// through an interface call escapes, which would cost one heap allocation per
// written element.
type leafHasher interface {
	Reset()
	WriteElement(e field.Element)
	WriteExt(e field.Ext)
	SumDigest() field.Octuplet
}

// koalaLeafHasher adapts [poseidon2.MDHasher] to [leafHasher].
type koalaLeafHasher struct{ *poseidon2.MDHasher }

func (h koalaLeafHasher) WriteElement(e field.Element) { h.WriteElements(e) }

func (h koalaLeafHasher) WriteExt(e field.Ext) {
	limbs := extLimbs(e)
	h.WriteElements(limbs[:]...)
}

// blsLeafHasher adapts [poseidon2.BLSOctupletMDHasher] to [leafHasher].
type blsLeafHasher struct{ *poseidon2.BLSOctupletMDHasher }

func (h blsLeafHasher) WriteElement(e field.Element) { h.WriteElements(e) }

func (h blsLeafHasher) WriteExt(e field.Ext) {
	limbs := extLimbs(e)
	h.WriteElements(limbs[:]...)
}

func (m MerkleHash) String() string {
	switch m {
	case MerkleHashKoalaBear:
		return "koalabear-poseidon2"
	case MerkleHashBLSPacked:
		return "bls-packed-poseidon2"
	default:
		return fmt.Sprintf("MerkleHash(%d)", uint8(m))
	}
}

// Validate returns an error when m is not a known Merkle hash.
func (m MerkleHash) Validate() error {
	if m >= merkleHashLast {
		return fmt.Errorf("fri: unknown Merkle hash %v", m)
	}
	return nil
}

// batched reports whether the mode has the batched (SIMD) hashing paths.
func (m MerkleHash) batched() bool { return m == MerkleHashKoalaBear }

func (m MerkleHash) newLeafHasher() leafHasher {
	if m == MerkleHashBLSPacked {
		return blsLeafHasher{poseidon2.NewBLSOctupletMDHasher()}
	}
	return koalaLeafHasher{poseidon2.NewMDHasher()}
}

// compress is the two-to-one node compression C.
func (m MerkleHash) compress(left, right field.Octuplet) field.Octuplet {
	if m == MerkleHashBLSPacked {
		return poseidon2.BLSCompressOctuplet(left, right)
	}
	return poseidon2.Compress(left, right)
}

// gnarkLeafHasher is the in-circuit leaf hashing interface shared by both
// modes.
type gnarkLeafHasher interface {
	Write(data ...circuit.Element)
	Sum() circuit.Octuplet
}

func (m MerkleHash) newLeafHasherGnark(api *circuit.KoalaBearAPI) gnarkLeafHasher {
	if m == MerkleHashBLSPacked {
		return poseidon2.NewBLSOctupletGnarkMDHasher(api.Frontend())
	}
	return poseidon2.NewKoalagnarkMDHasher(api.Frontend())
}

// compressGnark mirrors [MerkleHash.compress] for two children that are
// digests, which holds at every node above the leaves. In BLS-packed mode it
// rejects a child with a limb >= 2^30, which no digest encoding has.
func (m MerkleHash) compressGnark(api *circuit.KoalaBearAPI, left, right circuit.Octuplet) circuit.Octuplet {
	if m == MerkleHashBLSPacked {
		return poseidon2.BLSCompressOctupletGnark(api.Frontend(), left, right)
	}
	return poseidon2.KoalagnarkCompress(api, left, right)
}

// compressLeavesGnark mirrors [MerkleHash.compress] for two children that are
// raw octuplets rather than digests: the leaves of a FRI layer tree, which
// hold extension values. In BLS-packed mode their limbs can be any canonical
// value, so they are packed with the full canonical check.
func (m MerkleHash) compressLeavesGnark(api *circuit.KoalaBearAPI, left, right circuit.Octuplet) circuit.Octuplet {
	if m == MerkleHashBLSPacked {
		f := api.Frontend()
		l, r := poseidon2.BLSPackOctupletGnark(f, left), poseidon2.BLSPackOctupletGnark(f, right)
		return poseidon2.BLSCompressPackedGnark(f, l, r)
	}
	return poseidon2.KoalagnarkCompress(api, left, right)
}
