package poseidon2

// BLS-packed Merkle paths carried as one native BLS12-381 variable per node, the
// packed octuplet encoding of the digest, instead of an octuplet that each
// parent packs again.

import (
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/circuit"
	"github.com/consensys/gnark/frontend"
)

// BLSDigestToPackedGnark returns BLSPackOctuplet(BLSDigestToOctuplet(d)), the
// value a parent node compresses for a child of digest d. It is
// [BLSDigestToOctupletGnark] followed by [BLSPackDigestGnark], without the
// second pass: the limbs come straight from the range-checked split
// ([splitBLSDigestGnark]).
func BLSDigestToPackedGnark(api frontend.API, d frontend.Variable) frontend.Variable {
	var packed frontend.Variable = 0
	for _, limb := range splitBLSDigestGnark(api, d) {
		packed = api.Add(api.Mul(packed, 1<<BLSPackedBitsPerKoala), limb) // 30-bit limb in a 31-bit slot
	}
	return packed
}

// BLSCompressToPackedGnark compresses two packed children and returns the
// parent's packed encoding.
func BLSCompressToPackedGnark(api frontend.API, left, right frontend.Variable) frontend.Variable {
	return BLSDigestToPackedGnark(api, BLSNodeCompressGnark(api, left, right))
}

// BLSPackSiblingGnark packs a Merkle sibling octuplet without bringing its limbs
// to canonical form. A sibling is a free input of a Merkle path: the path
// binds only through the root, so the packed value may be any field element,
// and an honest (canonical) sibling packs exactly as natively.
//
// The limb is packed as stored, without reduction: o must be a witness
// octuplet (as Merkle siblings are), not a computed, lazily reduced one,
// whose limb would pack differently than natively.
//
// Use it only for a value the verifier hashes and never reads. Without the
// range checks the packing is not injective, so the root binds the packed
// value but not the octuplet: a value that is also read (a leaf, or the raw
// bottom sibling of a FRI layer tree) must be packed with
// [BLSPackOctupletGnark], so that what is hashed is what is used.
func BLSPackSiblingGnark(api frontend.API, o circuit.Octuplet) frontend.Variable {
	koalaAPI := circuit.NewAPI(api)
	var acc frontend.Variable = 0
	for i := range o {
		var v frontend.Variable
		if len(o[i].EV.Limbs) == 1 {
			v = o[i].EV.Limbs[0]
		} else {
			v = reducedLimb(koalaAPI, o[i])
		}
		acc = api.Add(api.Mul(acc, 1<<BLSPackedBitsPerKoala), v)
	}
	return acc
}

// SumPackedGnark returns the packed encoding of the leaf digest of the
// buffered elements.
func (h *BLSPackedGnarkHasher) SumPackedGnark() frontend.Variable {
	return BLSDigestToPackedGnark(h.api, h.Sum())
}
