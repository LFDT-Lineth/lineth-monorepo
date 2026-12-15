package gnark

import (
	"fmt"
	"math/big"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark-crypto/kzg"
	"github.com/consensys/gnark/backend/plonk"
	plonkbls12381 "github.com/consensys/gnark/backend/plonk/bls12-381"
	"github.com/consensys/gnark/constraint"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/scs"
)

// Wrapper is the PLONK wrapper of one wiop system: its circuit, compiled, and
// its proving key. The verifying key is the one the proving key carries.
type Wrapper struct {
	circuit *wiop.WrapperCircuit
	ccs     constraint.ConstraintSystem
	pk      plonk.ProvingKey
}

// allocate returns the unassigned wrapper circuit of sys, whose public inputs
// are the risc5 guest output and program VK.
func allocate(sys *wiop.System) *wiop.WrapperCircuit {
	return wiop.AllocateWrapperCircuit(sys, risc5.GuestPublicOutputsPI, risc5.ProgramVKPI)
}

// Compile returns the wrapper circuit of sys compiled to a BLS12-381 PLONK
// constraint system.
func Compile(sys *wiop.System) (constraint.ConstraintSystem, error) {
	ccs, err := frontend.Compile(ecc.BLS12_381.ScalarField(), scs.NewBuilder, allocate(sys))
	if err != nil {
		return nil, fmt.Errorf("gnark: compiling the wrapper circuit: %w", err)
	}
	return ccs, nil
}

// Setup runs the PLONK setup of the wrapper circuit of sys, compiled to ccs
// by [Compile], on the canonical and Lagrange KZG SRS (see [LoadSRS]).
func Setup(sys *wiop.System, ccs constraint.ConstraintSystem, srs, srsLagrange kzg.SRS) (*Wrapper, error) {
	pk, _, err := plonk.Setup(ccs, srs, srsLagrange)
	if err != nil {
		return nil, fmt.Errorf("gnark: PLONK setup: %w", err)
	}
	return &Wrapper{circuit: allocate(sys), ccs: ccs, pk: pk}, nil
}

// VerifyingKey returns the verifying key carried by the proving key.
func (w *Wrapper) VerifyingKey() plonk.VerifyingKey {
	vk, ok := w.pk.VerifyingKey().(plonk.VerifyingKey)
	if !ok {
		panic(fmt.Sprintf("gnark: the proving key carries a %T, not a verifying key", w.pk.VerifyingKey()))
	}
	return vk
}

// Prove proves the wiop proof (proof, pub) with PLONK and verifies the result
// before returning it, so a returned proof always verifies under
// [Wrapper.VerifyingKey].
func (w *Wrapper) Prove(proof wiop.Proof, pub wiop.PublicInput) (plonk.Proof, error) {
	assignment := w.circuit.AssignWrapperCircuit(proof, pub)
	full, err := frontend.NewWitness(assignment, ecc.BLS12_381.ScalarField())
	if err != nil {
		return nil, fmt.Errorf("gnark: wrapper witness: %w", err)
	}
	plonkProof, err := plonk.Prove(w.ccs, w.pk, full)
	if err != nil {
		return nil, fmt.Errorf("gnark: PLONK prove: %w", err)
	}
	guestOutput, ok := assignment.GuestOutput.(*big.Int)
	if !ok {
		panic(fmt.Sprintf("gnark: packed guest output is a %T, not a *big.Int", assignment.GuestOutput))
	}
	programVK, ok := assignment.ProgramVK.(*big.Int)
	if !ok {
		panic(fmt.Sprintf("gnark: packed program VK is a %T, not a *big.Int", assignment.ProgramVK))
	}
	if err := Verify(w.VerifyingKey(), plonkProof, guestOutput, programVK); err != nil {
		return nil, fmt.Errorf("gnark: the PLONK proof does not verify: %w", err)
	}
	return plonkProof, nil
}

// Verify checks a wrapper proof against its two public inputs: the packed
// guest output and the packed program VK (see [wiop.PackBigEndian]).
func Verify(vk plonk.VerifyingKey, proof plonk.Proof, guestOutput, programVK *big.Int) error {
	public, err := frontend.NewWitness(&wiop.WrapperCircuit{
		GuestOutput: guestOutput,
		ProgramVK:   programVK,
	}, ecc.BLS12_381.ScalarField(), frontend.PublicOnly())
	if err != nil {
		return fmt.Errorf("gnark: public witness: %w", err)
	}
	return plonk.Verify(proof, vk, public)
}

// EncodeSolidity writes a wrapper proof in the layout the Solidity verifier
// of [Wrapper.WriteAssets] reads.
func EncodeSolidity(proof plonk.Proof) ([]byte, error) {
	p, ok := proof.(*plonkbls12381.Proof)
	if !ok {
		return nil, fmt.Errorf("gnark: EncodeSolidity: got a %T, want a BLS12-381 PLONK proof", proof)
	}
	return p.MarshalSolidity(), nil
}
