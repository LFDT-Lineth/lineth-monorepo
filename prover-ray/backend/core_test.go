package backend

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestBuildInputs_InvertedRange rejects malformed block ranges.
func TestBuildInputs_InvertedRange(t *testing.T) {
	c := &Core{cfg: Config{}}
	_, err := c.buildInputs(Job{StartBlock: 5, EndBlock: 3, Type: ProofTypeL2Execution}, guestProgram{})
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrNotImplemented)
	require.Contains(t, err.Error(), "invalid block range")
}
