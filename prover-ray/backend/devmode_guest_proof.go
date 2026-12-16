package backend

import (
	"fmt"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
)

// DevmodeGuestProof returns the proof that dev-zkvm gives a job of type t
// whose guest has Program ID programID and whose output hash is outputHash,
// and the program VK that proof carries ([devProgramVK]).
//
// It lets a tool make the inner proofs a guest checks without running the
// guest below it: prover-ray/cmd/contract-fixtures feeds made-up rollup
// proofs to the real aggregation guest this way. The proofs are devmode
// proofs: anyone can make one, so they prove nothing.
func DevmodeGuestProof(
	t ProofType, outputHash []byte, programID [32]byte,
) (proof []byte, programVK [32]byte, err error) {
	if len(outputHash) != guestOutputHashSize {
		return nil, programVK, fmt.Errorf("output hash is %d bytes, want %d", len(outputHash), guestOutputHashSize)
	}
	vk := devProgramVK(programID)
	proof, err = devmodeProof(t, executedPublicInputs(outputHash, vk))
	if err != nil {
		return nil, programVK, err
	}
	return proof, field.OctupletToBytes(vk), nil
}
