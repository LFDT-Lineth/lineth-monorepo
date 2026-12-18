package aggregation

import (
	"encoding/binary"
	"fmt"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
)

// koalaBearModulus is 2^31 - 2^24 + 1. Each 4-byte limb of a program VK is a
// KoalaBear element, so it must be below it.
const koalaBearModulus = 0x7f000001

// innerProof returns a devmode proof that a guest with program VK vk output
// hash: the proof the aggregation guest checks for each rollup proof. Its
// public inputs are the 32 hash bytes, one per element, then the 8 VK limbs
// (big-endian 4-byte), as dev-zkvm proves a real rollup job (backend/core.go,
// executedPublicInputs). Anyone can make one, so it proves nothing.
func innerProof(hash []byte, vk [32]byte) ([]byte, error) {
	pub := make(wiop.PublicInput, 0, devmode.NumPublicInputs)
	for _, b := range hash {
		var e field.Element
		e.SetUint64(uint64(b))
		pub = append(pub, field.ElemFromBase(e))
	}
	for i := 0; i < len(vk); i += 4 {
		limb := binary.BigEndian.Uint32(vk[i:])
		if limb >= koalaBearModulus {
			return nil, fmt.Errorf("program VK limb %d is 0x%08x, not below the KoalaBear modulus", i/4, limb)
		}
		var e field.Element
		e.SetUint64(uint64(limb))
		pub = append(pub, field.ElemFromBase(e))
	}

	sys, err := devmode.NewSystem()
	if err != nil {
		return nil, fmt.Errorf("building the devmode system: %w", err)
	}
	proof, pub, err := devmode.Prove(sys, pub)
	if err != nil {
		return nil, err
	}
	return devmode.Encode(sys, proof, pub, devmode.GuestBase)
}
