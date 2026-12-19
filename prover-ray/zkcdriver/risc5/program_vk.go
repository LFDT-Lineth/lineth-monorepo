package risc5

import (
	"fmt"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	"github.com/sirupsen/logrus"
)

// NumProgramVK is the number of [ProgramVKPI] cells: one per limb of the
// commitment to [zkcdriver.ProgramRound].
const NumProgramVK = len(field.Octuplet{})

// ErrProgramVKMismatch is returned by the verifier when the public program VK
// differs from the commitment to [zkcdriver.ProgramRound]: it is
// [pcs.ErrCommitmentMismatch], which the [pcs.CommitmentCheck] of the VK
// returns.
var ErrProgramVKMismatch = pcs.ErrCommitmentMismatch

// RegisterProgramVK registers the commitment to [zkcdriver.ProgramRound], which
// holds the decoded program only, as the [ProgramVKPI] public inputs of sys.
// The cells are lazy so that they are resolved after the PCS commit action.
//
// Panics if the trace is in [zkcdriver.ProgramRound] too.
func RegisterProgramVK(sys *wiop.System) {

	// DynamicSizeRound is the trace round (see [zkcdriver.Define]).
	if sys.DynamicSizeRound == zkcdriver.ProgramRound {
		utils.Panic(
			"risc5: RegisterProgramVK: the trace is in the program round %d",
			zkcdriver.ProgramRound,
		)
	}

	var (
		ctx   = sys.Context.Childf("program-vk")
		round = sys.Rounds[zkcdriver.ProgramRound]
	)

	cells := make([]*wiop.Cell, NumProgramVK)
	for i := range cells {
		cells[i] = round.NewLazyCell(ctx.Childf("vk-%d", i), false,
			func(rt *wiop.Runtime) field.Gen {
				return field.ElemFromBase(programCommitment(rt)[i])
			})
		sys.RegisterPublicInputs(ProgramVKPI, cells[i], i)
	}

	// a check every verifier knows, the in-machine one included
	round.RegisterVerifierAction(&pcs.CommitmentCheck{Round: zkcdriver.ProgramRound, Cells: cells})
}

// programCommitment returns the commitment to [zkcdriver.ProgramRound]: zero
// in a system declared without a PCS.
func programCommitment(rt *wiop.Runtime) field.Octuplet {
	if !rt.System.Rounds[zkcdriver.ProgramRound].HasCommitment && rt.System.PCSMode() != 0 {
		logrus.Warnf(
			"No commitment found for round: %v. Did you reduce the current system using a PCS?",
			zkcdriver.ProgramRound)
	}
	return rt.Commitments[zkcdriver.ProgramRound]
}

// GetProgramVK returns the program verification key read from the public
// inputs pub of a proof over sys.
//
// Panics if a public input is missing or is an extension-field value.
func GetProgramVK(sys *wiop.System, pub wiop.PublicInput) field.Octuplet {
	var vk field.Octuplet
	for i := range vk {
		_, pos := sys.LookupPublicInputByTag(ProgramVKPI, i)
		if pos < 0 {
			utils.Panic("risc5: GetProgramVK: no public input registered for program-vk-%d", i)
		}
		if !pub[pos].IsBase() {
			utils.Panic("risc5: GetProgramVK: program-vk-%d must not be an extension-field value", i)
		}
		vk[i] = pub[pos].AsBase()
	}
	return vk
}

// CommitProgramRound returns the program VK of a proof over sys whose
// [zkcdriver.ProgramRound] is assigned by assign, without proving: it runs the
// prover actions of [zkcdriver.ProgramRound] alone, the PCS commit among them,
// on a fresh runtime, and returns the commitment the [ProgramVKPI] cells read.
//
// assign must assign every column of [zkcdriver.ProgramRound], and the round
// must be the first one, so that no earlier round has to be run.
//
// Returns an error if sys commits nothing to [zkcdriver.ProgramRound], as in a
// system compiled without a PCS.
func CommitProgramRound(sys *wiop.System, assign func(rt *wiop.Runtime)) (field.Octuplet, error) {
	if len(sys.Rounds) <= zkcdriver.ProgramRound || !sys.Rounds[zkcdriver.ProgramRound].HasCommitment {
		return field.Octuplet{}, fmt.Errorf("risc5: CommitProgramRound: the system commits nothing to round %d",
			zkcdriver.ProgramRound)
	}
	rt := wiop.NewRuntime(sys)
	if rt.CurrentRound().ID != zkcdriver.ProgramRound {
		return field.Octuplet{}, fmt.Errorf(
			"risc5: CommitProgramRound: the runtime starts at round %d, not at the program round %d",
			rt.CurrentRound().ID, zkcdriver.ProgramRound)
	}
	assign(rt)
	for _, a := range rt.CurrentRound().ProverActions {
		a.Run(rt)
	}
	return programCommitment(rt), nil
}
