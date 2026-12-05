package fri

import (
	"fmt"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/stretchr/testify/require"
)

// TestPCSVerifyGnarkBNPackedRejectsTamperedInput checks that the packed
// Merkle path of the input trees rejects a tampered input-tree sibling and a
// tampered sibling row of the bottom pair, natively and in circuit. Siblings
// are packed without a canonical check, so these are the inputs the circuit
// trusts least.
func TestPCSVerifyGnarkBNPackedRejectsTamperedInput(t *testing.T) {
	bn := WithMerkleHash(MerkleHashBNPacked)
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

				require.Error(t, fx.pcs.Verify(fx.input, tampered))
				_, bad := circuitFor(fx, tampered)
				require.ErrorContains(t, solvePCSCircuit(t, template, bad), "is not satisfied")
			})
		}
	}
}
