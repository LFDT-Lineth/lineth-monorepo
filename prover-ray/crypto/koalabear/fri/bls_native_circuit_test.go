package fri

import (
	"fmt"
	"math/big"
	"math/rand/v2"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/poseidon2"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/circuit"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils"
	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/scs"
	"github.com/consensys/gnark/std/math/emulated"
	"github.com/stretchr/testify/require"
)

// TestPCSVerifyGnarkBLSPackedRejectsTamperedInput checks that the packed
// Merkle path of the input trees rejects a tampered input-tree sibling and a
// tampered sibling row of the bottom pair, natively and in circuit. Siblings
// are packed without a canonical check, so these are the inputs the circuit
// trusts least.
func TestPCSVerifyGnarkBLSPackedRejectsTamperedInput(t *testing.T) {
	bn := WithMerkleHash(MerkleHashBLSPacked)
	cases := []struct {
		capHeight, extraRounds uint8
	}{{0, 0}, {pcsCircuitCapHeight, 0}, {pcsCircuitCapHeight, 1}}

	tamperings := []struct {
		name string
		edit func(op *InputTreeOpening)
	}{
		{"input sibling", func(op *InputTreeOpening) {
			op.Siblings = append([]field.Octuplet(nil), op.Siblings...)
			op.Siblings[0][5].SetUint64(op.Siblings[0][5].Uint64() ^ 1)
		}},
		{"bottom sibling row", func(op *InputTreeOpening) {
			op.Leaves = append([]*RowPair(nil), op.Leaves...)
			bottom := len(op.Leaves) - 1
			pair := *op.Leaves[bottom]
			row := pair[1]
			if len(row.Base) > 0 {
				row.Base = append([]field.Element(nil), row.Base...)
				row.Base[0].SetUint64(row.Base[0].Uint64() ^ 1)
			} else {
				row.Ext = append([]field.Ext(nil), row.Ext...)
				row.Ext[0].B0.A0.SetUint64(row.Ext[0].B0.A0.Uint64() ^ 1)
			}
			pair[1] = row
			op.Leaves[bottom] = &pair
		}},
	}

	for _, tc := range cases {
		for _, tm := range tamperings {
			t.Run(fmt.Sprintf("cap=%d/extra=%d/%s", tc.capHeight, tc.extraRounds, tm.name), func(t *testing.T) {
				fx := newPCSCircuitFixtureAt(t, tc.capHeight, tc.extraRounds, bn)
				template, _ := circuitFor(fx, fx.proof)

				tampered := fx.proof
				tampered.InputQueries = append([]InputQuery(nil), fx.proof.InputQueries...)
				q := append(InputQuery(nil), tampered.InputQueries[0]...)
				op := q[0]
				if tm.name == "input sibling" && len(op.Siblings) == 0 {
					t.Skip("no input sibling below the cap")
				}
				tm.edit(&op)
				q[0] = op
				tampered.InputQueries[0] = q

				require.ErrorContains(t, fx.pcs.Verify(fx.input, tampered), "invalid Merkle proof",
					"native verifier must reject a tampered %s", tm.name)
				_, bad := circuitFor(fx, tampered)
				require.ErrorContains(t, solvePCSCircuit(t, template, bad), "is not satisfied")
			})
		}
	}
}

// blsLayerBranchCircuit runs [blsAuthenticateToCap] alone on a FRI layer branch
// against its root (no cap), with nothing downstream reading the opened
// values. It checks that the function binds the values it opens by itself,
// rather than through the emulated range checks FRI folding happens to add.
type blsLayerBranchCircuit struct {
	Branch  GnarkBranch
	Root    circuit.Octuplet
	IdxBits []frontend.Variable
}

func (c *blsLayerBranchCircuit) Define(api frontend.API) error {
	f := circuit.NewAPI(api)
	blsAuthenticateToCap(f, c.Branch, c.IdxBits, blsPackFrontier(f, []circuit.Octuplet{c.Root}))
	return nil
}

// TestBLSAuthenticateToCapBindsBottomSibling forges the bottom sibling of a FRI
// layer branch: different coordinates whose unchecked packing equals the
// honest one, the last limb absorbing the difference as a large field element.
// The bottom sibling is the raw value f(−x) that FRI folds, so it must be
// packed with the range check; without it the forged branch would verify.
func TestBLSAuthenticateToCapBindsBottomSibling(t *testing.T) {
	const (
		numLeaves = 16
		idx       = 6
	)
	prng := rand.New(utils.NewRandSource(17))
	height := utils.Log2Ceil(numLeaves)
	levels := make([][]field.Octuplet, height+1)
	levels[height] = pseudoRandOctuplets(prng, numLeaves)
	tree := NewTree(MerkleHashBLSPacked, levels)
	branch := tree.OpenBranchToDepth(idx, 0)
	require.NoError(t, branch.AuthenticateToCap(MerkleHashBLSPacked, idx, []field.Octuplet{tree.Root()}),
		"native branch must authenticate")

	n := len(branch.Siblings)
	idxBits := make([]frontend.Variable, height)
	for i := range idxBits {
		idxBits[i] = (idx >> i) & 1
	}
	honest := func() *blsLayerBranchCircuit {
		return &blsLayerBranchCircuit{
			Branch:  GnarkBranch{Leaf: convertOctuplet(branch.Leaf, true), Siblings: convertOctuplets(branch.Siblings, true)},
			Root:    poseidon2.NewKoalagnarkOctuplet(tree.Root()),
			IdxBits: idxBits,
		}
	}
	template := &blsLayerBranchCircuit{
		Branch:  GnarkBranch{Siblings: make([]circuit.Octuplet, n)},
		IdxBits: make([]frontend.Variable, height),
	}
	solve := func(assignment *blsLayerBranchCircuit) error {
		modulus := ecc.BLS12_381.ScalarField()
		ccs, err := frontend.Compile(modulus, scs.NewBuilder, template)
		require.NoError(t, err, "circuit must compile")
		w, err := frontend.NewWitness(assignment, modulus)
		require.NoError(t, err, "witness must build")
		_, err = ccs.Solve(w)
		return err
	}

	require.NoError(t, solve(honest()), "honest layer branch must satisfy the circuit")

	// Forge: shift limbs 0..6, then solve limb 7 (slot weight 1) so the
	// packing, taken over the BLS12-381 field without range checks, is unchanged.
	bottom := branch.Siblings[n-1]
	packed := poseidon2.BLSPackOctuplet(bottom)
	target := packed.BigInt(new(big.Int))
	modulus := ecc.BLS12_381.ScalarField()
	var forged circuit.Octuplet
	acc := new(big.Int)
	for i := range 7 {
		v := new(big.Int).SetUint64(bottom[i].Uint64() + 1)
		forged[i] = circuit.Element{EV: emulated.Element[emulated.KoalaBear]{Limbs: []frontend.Variable{v}}}
		acc.Mul(acc, big.NewInt(1<<poseidon2.BLSPackedBitsPerKoala))
		acc.Add(acc, v)
	}
	acc.Mul(acc, big.NewInt(1<<poseidon2.BLSPackedBitsPerKoala))
	last := new(big.Int).Sub(target, acc)
	last.Mod(last, modulus)
	forged[7] = circuit.Element{EV: emulated.Element[emulated.KoalaBear]{Limbs: []frontend.Variable{last}}}

	bad := honest()
	bad.Branch.Siblings = append([]circuit.Octuplet(nil), bad.Branch.Siblings...)
	bad.Branch.Siblings[n-1] = forged
	require.ErrorContains(t, solve(bad), "is not satisfied",
		"circuit must reject a bottom sibling forged to pack like the honest one")
}
