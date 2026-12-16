package aggregation

import (
	"fmt"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/ssz"
	"golang.org/x/crypto/sha3"
)

// rollupOutputSchemaID is the schema id the rollup guest puts before its
// public inputs (0x0005). The hash of the two together is what a rollup
// proof proves, and what the aggregation guest checks it against.
var rollupOutputSchemaID = []byte{0x00, 0x05}

// Rollup is one made-up rollup proof: the public inputs a rollup guest would
// have output for blocks StartBlockNumber to PublicInputs.EndBlockNumber, and
// the Program ID of that made-up rollup guest. No rollup guest runs: the
// aggregation guest reads only these values and a devmode proof of them.
type Rollup struct {
	PublicInputs     ssz.RollupPublicInputs
	StartBlockNumber uint64
	ProgramID        [32]byte
}

// BuildRequest returns the aggregation request (SSZ, schema 0x0006) for
// rollups, in order, each with the devmode proof dev-zkvm would have given
// it. It also returns each rollup's program VK, which the aggregation guest
// lists in its output and L1 must allow (programKeys).
func BuildRequest(rollups []Rollup) (request []byte, programVKs [][32]byte, err error) {
	proofs := make([]ssz.RollupProof, len(rollups))
	programVKs = make([][32]byte, len(rollups))
	for i, r := range rollups {
		pi, err := ssz.EncodeRollupPublicInputs(r.PublicInputs)
		if err != nil {
			return nil, nil, fmt.Errorf("rollup %d: %w", i, err)
		}
		// The rollup guest's output hash: keccak256(schema id || public inputs).
		h := sha3.NewLegacyKeccak256()
		h.Write(rollupOutputSchemaID)
		h.Write(pi)
		proof, vk, err := backend.DevmodeGuestProof(backend.ProofTypeRollup, h.Sum(nil), r.ProgramID)
		if err != nil {
			return nil, nil, fmt.Errorf("rollup %d: devmode proof: %w", i, err)
		}
		proofs[i] = ssz.RollupProof{
			PublicInputsSSZ:  pi,
			StartBlockNumber: r.StartBlockNumber,
			Proof:            proof,
			ProgramVk:        vk,
		}
		programVKs[i] = vk
	}
	request, err = ssz.EncodeAggregationInput(ssz.AggregationInput{RollupProofs: proofs})
	if err != nil {
		return nil, nil, err
	}
	return request, programVKs, nil
}
