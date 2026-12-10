package fri

// In BN-packed mode, Merkle paths are folded on the packed encoding of each
// node (one native BN254 variable) rather than on octuplets: no re-pack of the
// ancestor at every level, no canonical check on siblings, native selects. The frontier node it lands on
// is packed with the digest check, so equality of the packed values is
// equality of the octuplets.

import (
	"math/big"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/poseidon2"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/circuit"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/std/selector"
)

// bnLeafPacked returns the packed digest of a leaf: the domain tag, the row
// widths, then elems, hashed with the BN-packed hasher.
func bnLeafPacked(api *circuit.KoalaBearAPI, baseWidth, extWidth int, elems []circuit.Element) frontend.Variable {
	h := poseidon2.NewBNPackedGnarkHasher(api.Frontend())
	var tag field.Element
	tag.SetUint64(LeafDomainTag)
	h.Write(api.ConstBig(tag.BigInt(new(big.Int))), api.Const(int64(baseWidth)), api.Const(int64(extWidth)))
	h.Write(elems...)
	return h.SumPackedGnark()
}

// bnRowPacked returns the packed leaf digest of one opened row.
func bnRowPacked(api *circuit.KoalaBearAPI, row GnarkRowOpening) frontend.Variable {
	return bnLeafPacked(api, len(row.Base), len(row.Ext), rowOpeningElementsGnark(row))
}

// bnAuxPairGroupsPacked mirrors [hashAuxPairGroupsGnark]: one packed leaf
// digest per group of the row pair, each over the group's self and sibling
// rows in left-right order (swapped when isOdd).
func bnAuxPairGroupsPacked(
	api *circuit.KoalaBearAPI, pair GnarkRowPair, groups []GroupShape, isOdd frontend.Variable,
) []frontend.Variable {
	groups = pairGroupsGnark(pair, groups)           // nil means one group over the whole row; panics on a width mismatch
	self := splitRowOpeningGnark(pair[0], groups)    // queried row, cut into per-group column slices
	sibling := splitRowOpeningGnark(pair[1], groups) // its sibling row, cut the same way
	res := make([]frontend.Variable, len(groups))
	for i := range groups {
		first := rowOpeningElementsGnark(self[i]) // flatten: base values, then 6 coordinates per ext value
		second := rowOpeningElementsGnark(sibling[i])
		seq := make([]circuit.Element, 0, 2*len(first)) // leaf input: both rows of the group
		for k := range first {
			seq = append(seq, api.Select(isOdd, second[k], first[k])) // even row (2j) first
		}
		for k := range second {
			seq = append(seq, api.Select(isOdd, first[k], second[k])) // then odd row (2j+1)
		}
		res[i] = bnLeafPacked(api, len(self[i].Base), len(self[i].Ext), seq) // header widths are per row, not per pair
	}
	return res
}

// bnFoldPacked mirrors [foldOneLevelGnark] for digest children: it compresses
// the packed ancestor with its sibling (the ancestor is the right child when
// isOdd), then folds in the aux pair's group digests, if any.
func bnFoldPacked(
	api *circuit.KoalaBearAPI, ancestor, sibling frontend.Variable, aux *GnarkRowPair, groups []GroupShape,
	isOdd frontend.Variable,
) frontend.Variable {
	f := api.Frontend()
	// isOdd is this level's bit of the leaf index (idxBits): 1 when the ancestor is a right child.
	left := f.Select(isOdd, sibling, ancestor)
	right := f.Select(isOdd, ancestor, sibling)
	res := poseidon2.BNCompressToPackedGnark(f, left, right)
	if aux != nil {
		for _, d := range bnAuxPairGroupsPacked(api, *aux, groups, isOdd) {
			res = poseidon2.BNCompressToPackedGnark(f, res, d)
		}
	}
	return res
}

// bnPackFrontier packs each frontier node with the digest check, so equal
// packed values mean equal octuplets. It runs once per tree, outside the query
// loop: the packing does not depend on the query.
func bnPackFrontier(api *circuit.KoalaBearAPI, frontier []circuit.Octuplet) []frontend.Variable {
	f := api.Frontend()
	packed := make([]frontend.Variable, len(frontier))
	for i := range frontier {
		packed[i] = poseidon2.BNPackDigestGnark(f, frontier[i])
	}
	return packed
}

// bnAssertFrontier constrains the packed ancestor to equal packed[idx], with
// idx given by selBits. packed comes from [bnPackFrontier].
func bnAssertFrontier(
	api *circuit.KoalaBearAPI, ancestor frontend.Variable, packed []frontend.Variable, selBits []frontend.Variable,
) {
	f := api.Frontend()
	if len(packed) == 1 { // no cap: the frontier is the root, nothing to select
		f.AssertIsEqual(ancestor, packed[0])
		return
	}
	f.AssertIsEqual(ancestor, selector.Mux(f, f.FromBinary(selBits...), packed...))
}

// bnAuthenticateInputToCap mirrors [authenticateInputToCapGnark] on packed
// nodes: it hashes the bottom row pair, folds the path up to depth, then checks
// the frontier node the index lands on.
func bnAuthenticateInputToCap(
	api *circuit.KoalaBearAPI, branch GnarkInputTreeOpening, idxBits []frontend.Variable,
	frontier []frontend.Variable, depth int, levelGroups [][]GroupShape,
) {
	f := api.Frontend()
	numLevels := len(branch.Leaves)      // tree height; level 0 is under the root, numLevels-1 the bottom
	bottom := branch.Leaves[numLevels-1] // largest table: the queried row and its neighbour
	var bottomGroups []GroupShape
	if numLevels-1 < len(levelGroups) {
		bottomGroups = levelGroups[numLevels-1] // nil: the bottom table is not grouped
	}
	// idxBits[k] is passed below as isOdd for the level k steps above the bottom.
	var ancestor frontend.Variable
	if bottomGroups != nil {
		// Grouped bottom: one leaf per group over both rows, ordered by bit 0.
		digests := bnAuxPairGroupsPacked(api, bottom, bottomGroups, idxBits[0])
		ancestor = digests[0]
		for _, d := range digests[1:] {
			ancestor = poseidon2.BNCompressToPackedGnark(f, ancestor, d) // chain the group digests into one node
		}
	} else {
		// Plain bottom: one leaf per row, compressed in the order bit 0 gives.
		ancestor = bnRowPacked(api, bottom[0])
		sibling := bnRowPacked(api, bottom[1])
		ancestor = bnFoldPacked(api, ancestor, sibling, nil, nil, idxBits[0])
	}
	// ancestor is now the node above the bottom pair; climb to the frontier depth.
	for level := numLevels - 2; level >= depth; level-- {
		var aux *GnarkRowPair
		if !branch.Leaves[level][0].isAbsent() { // a smaller table is attached here (fixed by the shape, not the witness)
			aux = &branch.Leaves[level]
		}
		var groups []GroupShape
		if level < len(levelGroups) {
			groups = levelGroups[level] // the attached table's groups; nil means one leaf for the pair
		}
		// The sibling is a free input, only hashed: no canonical check.
		sibling := poseidon2.BNPackSiblingGnark(f, branch.Siblings[level-depth])
		// The bit is this level's parity (height above the bottom): it orders the children and the aux rows.
		ancestor = bnFoldPacked(api, ancestor, sibling, aux, groups, idxBits[numLevels-1-level])
	}
	// The top bits pick the frontier node; there are none without a cap.
	bnAssertFrontier(api, ancestor, frontier, idxBits[numLevels-depth:numLevels])
}

// bnAuthenticateToCap mirrors [authenticateToCapGnark] for a FRI layer tree:
// its leaf and bottom sibling are raw extension values, f(x) and f(−x), and
// FRI folds both. They are packed with the canonical check, so the packing
// binds the values FRI uses whatever the caller does with them. The siblings
// above are digests, only hashed, and are packed without the check.
func bnAuthenticateToCap(
	api *circuit.KoalaBearAPI, branch GnarkBranch, idxBits []frontend.Variable, frontier []frontend.Variable,
) {
	f := api.Frontend()
	n := len(branch.Siblings)
	depth := frontierDepth(len(frontier))
	ancestor := poseidon2.BNPackOctupletGnark(f, branch.Leaf)
	for i := n - 1; i >= 0; i-- {
		var sibling frontend.Variable
		if i == n-1 {
			sibling = poseidon2.BNPackOctupletGnark(f, branch.Siblings[i]) // bottom sibling: a raw value FRI folds
		} else {
			sibling = poseidon2.BNPackSiblingGnark(f, branch.Siblings[i]) // a digest, only hashed
		}
		ancestor = bnFoldPacked(api, ancestor, sibling, nil, nil, idxBits[n-1-i])
	}
	bnAssertFrontier(api, ancestor, frontier, idxBits[n:n+depth])
}
