package aggregation

import (
	"fmt"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/ssz"
	"golang.org/x/crypto/sha3"
)

// rollupOutputSchemaID is the schema id the rollup guest puts before its
// public inputs (0x0005). The hash of the two together is what a rollup
// proof proves, and what the aggregation guest checks it against.
var rollupOutputSchemaID = []byte{0x00, 0x05}

// Rollup is one made-up rollup proof: the public inputs a rollup guest would
// have output for blocks StartBlockNumber to PublicInputs.EndBlockNumber, and
// the program VK its proof is under. No rollup guest runs: the aggregation
// guest reads only these values and a devmode proof of them. The guest lists
// ProgramVK in its output, so L1 must allow it (programKeys).
type Rollup struct {
	PublicInputs     ssz.RollupPublicInputs
	StartBlockNumber uint64
	ProgramVK        [32]byte
}

// BuildRequest returns the aggregation request (SSZ, schema 0x0006) for
// rollups, in order, each with a devmode proof of its public inputs.
func BuildRequest(rollups []Rollup) ([]byte, error) {
	proofs := make([]ssz.RollupProof, len(rollups))
	for i, r := range rollups {
		pi, err := ssz.EncodeRollupPublicInputs(r.PublicInputs)
		if err != nil {
			return nil, fmt.Errorf("rollup %d: %w", i, err)
		}
		// The rollup guest's output hash: keccak256(schema id || public inputs).
		h := sha3.NewLegacyKeccak256()
		h.Write(rollupOutputSchemaID)
		h.Write(pi)
		proof, err := innerProof(h.Sum(nil), r.ProgramVK)
		if err != nil {
			return nil, fmt.Errorf("rollup %d: devmode proof: %w", i, err)
		}
		proofs[i] = ssz.RollupProof{
			PublicInputsSSZ:  pi,
			StartBlockNumber: r.StartBlockNumber,
			Proof:            proof,
			ProgramVk:        r.ProgramVK,
		}
	}
	return ssz.EncodeAggregationInput(ssz.AggregationInput{RollupProofs: proofs})
}
