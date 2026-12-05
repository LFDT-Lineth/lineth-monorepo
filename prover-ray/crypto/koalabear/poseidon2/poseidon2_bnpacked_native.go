package poseidon2

// #4678 item 6: BN-packed Merkle paths carried as
// one native BN254 variable per node, the packed octuplet encoding of the
// digest, instead of an octuplet that each parent packs again.

import (
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/circuit"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/std/rangecheck"
)

// BNDigestToPackedGnark returns BNPackOctuplet(BNDigestToOctuplet(d)), the
// value a parent node compresses for a child of digest d. It is
// [BNDigestToOctupletGnark] followed by [BNPackDigestGnark], without the
// second pass: the limbs come straight from the range-checked split.
func BNDigestToPackedGnark(api frontend.API, d frontend.Variable) frontend.Variable {
	out, err := api.Compiler().NewHint(bnDigestSplitHint, bnDigestNbLimbs+1, d)
	if err != nil {
		panic(err)
	}
	rc := rangecheck.New(api)
	high := out[bnDigestNbLimbs]
	rc.Check(high, bnDigestHighBits)
	var low, packed frontend.Variable = 0, 0
	for i := range bnDigestNbLimbs {
		rc.Check(out[i], bnDigestLimbBits)
		low = api.Add(api.Mul(low, 1<<bnDigestLimbBits), out[i])
		packed = api.Add(api.Mul(packed, 1<<BNPackedBitsPerKoala), out[i])
	}
	api.AssertIsEqual(api.Add(api.Mul(high, bnTwoPowOctupletCapacity), low), d)
	assertBelowModulus(api, rc, high, low)
	return packed
}

// BNCompressToPackedGnark compresses two packed children and returns the
// parent's packed encoding.
func BNCompressToPackedGnark(api frontend.API, left, right frontend.Variable) frontend.Variable {
	return BNDigestToPackedGnark(api, BNNodeCompressGnark(api, left, right))
}

// BNPackSiblingGnark packs a Merkle sibling octuplet without bringing its limbs
// to canonical form. A sibling is a free input of a Merkle path: the path
// binds only through the root, so the packed value may be any field element,
// and an honest (canonical) sibling packs exactly as natively.
func BNPackSiblingGnark(api frontend.API, o circuit.Octuplet) frontend.Variable {
	koalaAPI := circuit.NewAPI(api)
	var acc frontend.Variable = 0
	for i := range o {
		var v frontend.Variable
		if len(o[i].EV.Limbs) == 1 {
			v = o[i].EV.Limbs[0]
		} else {
			v = reducedLimb(koalaAPI, o[i])
		}
		acc = api.Add(api.Mul(acc, 1<<BNPackedBitsPerKoala), v)
	}
	return acc
}

// SumPackedGnark returns the packed encoding of the leaf digest of the
// buffered elements.
func (h *BNPackedGnarkHasher) SumPackedGnark() frontend.Variable {
	return BNDigestToPackedGnark(h.api, h.Sum())
}
