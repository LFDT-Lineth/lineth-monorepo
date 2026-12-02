package recursion

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestChipRows checks that ChipRows names every chip, and that the program
// compiles each chip with rows into a module of their padded height, and
// skips the others.
func TestChipRows(t *testing.T) {
	m, _ := publicProgram()
	rows := m.ChipRows()
	require.Len(t, rows, len(m.chips()), "every chip should be listed")
	require.Positive(t, rows[e6Mod], "the program multiplies, so the e6 chip has rows")

	p, err := m.Compile(testPCSOpts...)
	require.NoError(t, err)
	sizes := make(map[string]int)
	for _, mod := range p.modules {
		sizes[mod.name] = mod.mod.Size()
	}
	for name, n := range rows {
		if n == 0 {
			require.NotContains(t, sizes, name, "chip %s has no rows, so no module", name)
			continue
		}
		require.Equal(t, height(n), sizes[name], "chip %s: %d rows", name, n)
	}
}
