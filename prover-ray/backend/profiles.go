package backend

import (
	"fmt"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
)

// VerifierTarget is the verifier a job's final proof is made for.
type VerifierTarget string

const (
	// TargetZig is verifier-ray, run by the guest of the next layer.
	TargetZig VerifierTarget = "zig"
	// TargetGnark is the BN254 PLONK wrapper circuit, whose proof L1 reads.
	TargetGnark VerifierTarget = "gnark"
)

// TargetOf returns the target verifier of the proofs of type t.
func TargetOf(t ProofType) (VerifierTarget, error) {
	switch t {
	case ProofTypeL2Execution, ProofTypeRollup:
		return TargetZig, nil
	case ProofTypeRollupAggregation:
		return TargetGnark, nil
	}
	return "", fmt.Errorf("no target verifier for proof type %q: %w", t, ErrNotImplemented)
}

// profile is the PCS configuration of the systems full proves with: the shard
// system, the leaf and internal programs of the conglomeration tree, which
// share theirs, and the root program of each target.
type profile struct {
	shard []compilers.Option
	node  []compilers.Option
	roots map[VerifierTarget][]compilers.Option
}

// fullProfile is the profile of full. The shard system is size-oblivious, as
// the in-machine verifier of its proofs needs. The node programs' query count
// keeps the root at 2^20 rows, which the gnark root needs for a blowup of 16:
// its wrapper circuit then fits under 2^28 constraints (see issue #4678).
func fullProfile() profile {
	return profile{
		shard: []compilers.Option{compilers.ConfigurePCS(pcs.WithSizeOblivious())},
		node:  []compilers.Option{compilers.ConfigurePCS(pcs.WithRSBlowup(4), pcs.WithFRINumQueries(115))},
		roots: map[VerifierTarget][]compilers.Option{
			TargetZig: {compilers.ConfigurePCS(pcs.WithColumnElision(), pcs.WithOptimalMerkleCap())},
			TargetGnark: {compilers.ConfigurePCS(
				pcs.WithMerkleHash(fri.MerkleHashBNPacked), pcs.WithRSBlowup(16), pcs.WithFRINumQueries(58),
			)},
		},
	}
}
