package pcs

import (
	"errors"
	"fmt"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
)

// ErrCommitmentMismatch is returned by [CommitmentCheck] when its cells differ
// from the commitment to its round.
var ErrCommitmentMismatch = errors.New("pcs: commitment mismatch")

// CommitmentCheck is a verifier action checking that Cells, one base-field
// cell per limb, equal the commitment to round Round: e.g. to expose the
// commitment to a round as public inputs, which lazy cells of the round
// assign. A round without a commitment, in a system declared without a PCS,
// has the zero commitment; under a PCS, the round must be committed.
//
// Every verifier of a system must run it: the native one, and the in-machine
// verifier (package recursion), which checks the cells against the
// commitment's digest cell.
type CommitmentCheck struct {
	Round int
	Cells []*wiop.Cell
}

// Commitment returns the commitment c checks the cells against, after
// checking that its round is committed under a PCS and that c has a cell per
// limb.
func (c *CommitmentCheck) Commitment(sys *wiop.System, commitments map[int]field.Octuplet) (field.Octuplet, error) {
	if len(c.Cells) != len(field.Octuplet{}) {
		return field.Octuplet{}, fmt.Errorf("pcs: a commitment check of round %d has %d cells, want %d",
			c.Round, len(c.Cells), len(field.Octuplet{}))
	}
	if c.Round < 0 || c.Round >= len(sys.Rounds) {
		return field.Octuplet{}, fmt.Errorf("pcs: a commitment check of the missing round %d", c.Round)
	}
	if !sys.Rounds[c.Round].HasCommitment {
		if sys.PCSMode() == 1 {
			return field.Octuplet{}, fmt.Errorf("pcs: a commitment check of the uncommitted round %d", c.Round)
		}
		return field.Octuplet{}, nil
	}
	return commitments[c.Round], nil
}

// Check implements [wiop.VerifierAction].
func (c *CommitmentCheck) Check(rt *wiop.Runtime) error {
	commitment, err := c.Commitment(rt.System, rt.Commitments)
	if err != nil {
		return err
	}
	for i, cell := range c.Cells {
		// an extension value is rejected
		v := rt.GetCellValue(cell)
		if !v.IsBase() || commitment[i] != v.AsBase() {
			return fmt.Errorf("%w: round %d, limb %d (%q)", ErrCommitmentMismatch, c.Round, i, cell.Context.Path())
		}
	}
	return nil
}
