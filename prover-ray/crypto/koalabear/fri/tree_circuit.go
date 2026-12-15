package fri

import (
	"fmt"
	"math/bits"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/circuit"
	"github.com/consensys/gnark/frontend"
)

// This file is the in-circuit counterpart of the Merkle capping primitives in
// tree.go. Every function mirrors a native one and must be kept in lock-step
// with it; pcs_circuit_test.go checks them against the native implementations.
//
// The running FRI trees are aux-free, so the caps and branches handled here
// carry no auxiliary digests. Input trees keep their own capped path in
// pcs_circuit.go, where auxiliary rows are folded in.

// gnarkFrontier is an authenticated cap frontier, as the query loop consumes
// it. Packed holds the nodes packed once for [MerkleHashBLSPacked] (nil for the
// other hashes), so no query re-packs them.
type gnarkFrontier struct {
	Nodes  []circuit.Octuplet
	Packed []frontend.Variable
}

// newGnarkFrontier wraps an authenticated frontier, packing it when hash is
// [MerkleHashBLSPacked].
func newGnarkFrontier(api *circuit.KoalaBearAPI, hash MerkleHash, nodes []circuit.Octuplet) gnarkFrontier {
	res := gnarkFrontier{Nodes: nodes}
	if hash == MerkleHashBLSPacked {
		res.Packed = blsPackFrontier(api, nodes)
	}
	return res
}

// GnarkMerkleCap mirrors [MerkleCap] for aux-free trees: Nodes is the depth-d
// frontier, left to right, and a depth-zero cap is the empty slice, standing
// for the trusted root itself.
type GnarkMerkleCap struct {
	Nodes []circuit.Octuplet
}

// NewGnarkMerkleCap converts a native cap into its witness assignment.
func NewGnarkMerkleCap(c MerkleCap) GnarkMerkleCap {
	return convertMerkleCap(c, true)
}

// AllocateGnarkMerkleCap returns an unassigned cap with the same geometry as c.
func AllocateGnarkMerkleCap(c MerkleCap) GnarkMerkleCap {
	return convertMerkleCap(c, false)
}

func convertMerkleCap(c MerkleCap, withValues bool) GnarkMerkleCap {
	// Auxiliary digests only arise in multi-level trees; the running trees
	// this mirrors are single-level, so every Aux entry is nil. Reject a cap
	// that carries one rather than silently dropping it from the circuit.
	for _, aux := range c.Aux {
		if aux != nil {
			panic("fri: GnarkMerkleCap: auxiliary digests are not supported")
		}
	}
	return GnarkMerkleCap{Nodes: convertOctuplets(c.Nodes, withValues)}
}

// recoverCapRootGnark mirrors [capRoot]. injections lists, in heap order, the
// digests injected into each node above the frontier, in injection order; it
// may be nil, or hold empty entries, for the nodes that have none. The running
// trees pass nil throughout, while input trees supply digests rebuilt from
// their revealed tables.
func recoverCapRootGnark(
	api *circuit.KoalaBearAPI, hash MerkleHash, nodes []circuit.Octuplet, injections [][]circuit.Octuplet,
) circuit.Octuplet {
	n := len(nodes)
	if n == 0 {
		panic("fri: recoverCapRootGnark: empty cap has no root")
	}
	if n&(n-1) != 0 {
		panic(fmt.Sprintf("fri: recoverCapRootGnark: cap has %d nodes, want a power of two", n))
	}
	if injections != nil && len(injections) != n-1 {
		panic(fmt.Sprintf("fri: recoverCapRootGnark: cap has %d injection lists, want %d", len(injections), n-1))
	}

	work := make([]circuit.Octuplet, 2*n-1)
	copy(work[n-1:], nodes)
	for i := n - 2; i >= 0; i-- {
		work[i] = hash.compressGnark(api, work[2*i+1], work[2*i+2])
		if injections != nil {
			for _, injected := range injections[i] {
				work[i] = hash.compressGnark(api, work[i], injected)
			}
		}
	}
	return work[0]
}

// authenticateCapGnark mirrors [MerkleCap.Authenticate]: it constrains the cap
// to reconstruct the trusted root, and returns the frontier every branch of
// that tree is then checked against. A depth-zero cap must be empty and the
// frontier is the root alone.
func authenticateCapGnark(
	api *circuit.KoalaBearAPI, hash MerkleHash, treeCap GnarkMerkleCap, depth int, root circuit.Octuplet,
) []circuit.Octuplet {
	if depth == 0 {
		if len(treeCap.Nodes) != 0 {
			panic(fmt.Sprintf("fri: authenticateCapGnark: depth-zero cap has %d nodes, want 0", len(treeCap.Nodes)))
		}
		return []circuit.Octuplet{root}
	}
	if want := 1 << depth; len(treeCap.Nodes) != want {
		panic(fmt.Sprintf("fri: authenticateCapGnark: cap has %d nodes, want %d", len(treeCap.Nodes), want))
	}
	assertOctupletEqual(api, recoverCapRootGnark(api, hash, treeCap.Nodes, nil), root)
	return treeCap.Nodes
}

// authenticateToCapGnark mirrors [Branch.AuthenticateToCap]: fold the branch
// from its leaf up to the frontier, then constrain the result to equal the
// frontier node the opening index lands on.
//
// idxBits are the little-endian bits of the leaf index within the capped tree,
// low bit first. The first len(branch.Siblings) of them drive the fold; the
// remaining log2(len(frontier)) select the frontier node, mirroring the native
// `ancestor == frontier[currPos]` check where currPos is idx shifted right
// past the folded levels. The selection is a multiplexer over the whole
// frontier, since the index is a circuit variable.
//
// The branch is a FRI layer tree's: its leaf and its bottom sibling are raw
// extension values, not digests, which the first fold accounts for.
func authenticateToCapGnark(
	api *circuit.KoalaBearAPI, hash MerkleHash, branch GnarkBranch, idxBits []frontend.Variable,
	frontier gnarkFrontier,
) {
	n := len(branch.Siblings)
	depth := frontierDepth(len(frontier.Nodes))
	if len(idxBits) < n+depth {
		panic(fmt.Sprintf("fri: authenticateToCapGnark: got %d index bits, need %d", len(idxBits), n+depth))
	}

	if hash == MerkleHashBLSPacked { // cheaper path on packed BLS12-381 nodes, see bls_native_circuit.go
		blsAuthenticateToCap(api, branch, idxBits, frontier.Packed)
		return
	}
	ancestor := branch.Leaf
	for i := n - 1; i >= 0; i-- {
		ancestor = foldOneLevelGnark(api, hash, ancestor, branch.Siblings[i], nil, nil, idxBits[n-1-i], i == n-1)
	}
	assertOctupletEqual(api, ancestor, selectFrontierNodeGnark(api, frontier.Nodes, idxBits[n:n+depth]))
}

// selectFrontierNodeGnark returns frontier[idx], idx being the little-endian
// bits selBits. A single-node frontier needs no selection.
func selectFrontierNodeGnark(
	api *circuit.KoalaBearAPI, frontier []circuit.Octuplet, selBits []frontend.Variable,
) circuit.Octuplet {
	if len(frontier) == 1 {
		return frontier[0]
	}
	sel := api.Frontend().FromBinary(selBits...)

	var res circuit.Octuplet
	coord := make([]circuit.Element, len(frontier))
	for c := range res {
		for i := range frontier {
			coord[i] = frontier[i][c]
		}
		res[c] = api.Mux(sel, coord...)
	}
	return res
}

// frontierDepth returns the cap depth a frontier of the given size encodes.
func frontierDepth(size int) int {
	if size == 0 || size&(size-1) != 0 {
		panic(fmt.Sprintf("fri: frontier has %d nodes, want a power of two", size))
	}
	return bits.TrailingZeros(uint(size))
}
