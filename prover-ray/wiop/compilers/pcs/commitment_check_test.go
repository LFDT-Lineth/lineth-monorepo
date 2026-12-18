package pcs

import (
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/stretchr/testify/require"
)

// TestCommitmentCheck_Commitment: the commitment a CommitmentCheck checks its
// cells against, per round state and PCS mode.
func TestCommitmentCheck_Commitment(t *testing.T) {
	newCheck := func(ncells int) (*wiop.System, *CommitmentCheck) {
		sys := wiop.NewSystemf("commitment-check")
		r := sys.NewRound()
		cells := make([]*wiop.Cell, ncells)
		for i := range cells {
			cells[i] = r.NewCell(sys.Context.Childf("c-%d", i), false)
		}
		return sys, &CommitmentCheck{Round: r.ID, Cells: cells}
	}
	want := field.Octuplet{}
	for i := range want {
		want[i] = field.NewElement(uint64(i + 1))
	}
	commitments := map[int]field.Octuplet{0: want}

	sys, c := newCheck(len(want))
	sys.Rounds[0].HasCommitment = true
	got, err := c.Commitment(sys, commitments)
	require.NoError(t, err)
	require.Equal(t, want, got, "a committed round's commitment")

	sys, c = newCheck(len(want))
	sys.DeclareNoPCS()
	got, err = c.Commitment(sys, commitments)
	require.NoError(t, err)
	require.Equal(t, field.Octuplet{}, got, "without a PCS, the zero commitment")

	sys, c = newCheck(len(want))
	sys.SelectPCS()
	_, err = c.Commitment(sys, commitments)
	require.ErrorContains(t, err, "uncommitted round 0", "under a PCS, the round must be committed")

	sys, c = newCheck(len(want) - 1)
	_, err = c.Commitment(sys, commitments)
	require.ErrorContains(t, err, "has 7 cells, want 8")

	sys, c = newCheck(len(want))
	c.Round = 1
	_, err = c.Commitment(sys, commitments)
	require.ErrorContains(t, err, "missing round 1")
}
