package targets

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTargetValidAndParse(t *testing.T) {
	for _, want := range []Target{Zig, Gnark} {
		assert.True(t, want.Valid())
		got, err := Parse(string(want))
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}

	for _, bad := range []string{"", "ZIG", "solidity", "unknown"} {
		assert.False(t, Target(bad).Valid())
		_, err := Parse(bad)
		require.ErrorContains(t, err, "unknown target")
	}
}
