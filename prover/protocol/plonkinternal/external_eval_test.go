package plonkinternal

import (
	"fmt"
	"math/big"
	"testing"

	"github.com/consensys/gnark/backend/witness"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/std/math/emulated"
	"github.com/consensys/gnark/std/multicommit"
	"github.com/consensys/linea-monorepo/prover/maths/field"
	"github.com/consensys/linea-monorepo/prover/protocol/compiler/dummy"
	"github.com/consensys/linea-monorepo/prover/protocol/wizard"
	"github.com/consensys/linea-monorepo/prover/utils/gnarkutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testExternalEvalCircuit delegates evaluations of its inputs at the
// commitment and at its square (two wide commitment callbacks) and does not
// use the results: only the wizard can catch a wrong evaluation. One input is
// used with a coefficient (3*A[1]) to exercise scaled wires.
type testExternalEvalCircuit struct {
	A [5]frontend.Variable `gnark:",public"`
}

func (c *testExternalEvalCircuit) Define(api frontend.API) error {
	ce := api.(emulated.ChallengeEvaluator)
	limbs := []frontend.Variable{c.A[0], api.Mul(c.A[1], 3), c.A[2], c.A[3], c.A[4]}
	for range 2 {
		multicommit.WithWideCommitment(api, func(api frontend.API, cmt []frontend.Variable) error {
			if _, ok := ce.EvalAtChallenge(limbs[:3], cmt); !ok {
				return fmt.Errorf("evaluation not delegated")
			}
			if _, ok := ce.EvalAtChallenge(limbs[1:], cmt); !ok {
				return fmt.Errorf("evaluation not delegated")
			}
			return nil
		}, 4, c.A[:]...)
	}
	return nil
}

func proveAndVerifyExternalEval(t *testing.T) error {
	var pa PlonkInWizardProverAction
	compiled := wizard.Compile(
		func(build *wizard.Builder) {
			pa = PlonkCheck(build.CompiledIOP, "PLONK", 0, &testExternalEvalCircuit{}, 2,
				WithRangecheck(16, 1, true)).GetPlonkProverAction()
		},
		dummy.Compile,
	)
	w := func(off uint64) witness.Witness {
		return gnarkutil.WitnessFromNativeKoala(
			field.NewElement(off+11), field.NewElement(off+22), field.NewElement(off+33),
			field.NewElement(off+44), field.NewElement(off+55))
	}
	var err error
	func() {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("prover panicked: %v", r)
			}
		}()
		proof := wizard.Prove(compiled, func(run *wizard.ProverRuntime) {
			pa.Run(run, []witness.Witness{w(0), w(100)})
		})
		err = wizard.Verify(compiled, proof)
	}()
	return err
}

func TestExternalEvalHonest(t *testing.T) {
	require.NoError(t, proveAndVerifyExternalEval(t))
}

// TestExternalEvalWrongOutput checks that the wizard rejects a wrong claimed
// evaluation, for each evaluation and each coordinate.
func TestExternalEvalWrongOutput(t *testing.T) {
	const nbEvalsPerInstance = 4
	for target := 0; target < nbEvalsPerInstance; target++ {
		for coord := 0; coord < 4; coord++ {
			t.Run(fmt.Sprintf("eval-%d-coord-%d", target, coord), func(t *testing.T) {
				call := 0
				evalAtChallengeHintFault = func(out []*big.Int) {
					if call%nbEvalsPerInstance == target {
						out[coord].Add(out[coord], big.NewInt(1))
					}
					call++
				}
				defer func() { evalAtChallengeHintFault = nil }()
				assert.Error(t, proveAndVerifyExternalEval(t))
			})
		}
	}
}
