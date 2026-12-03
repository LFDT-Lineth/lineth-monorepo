package fieldopair

import (
	"io/fs"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSources checks that the accelerator is plugged into the pinned sources:
// each splice anchors on exactly one place, so a change upstream fails here
// rather than in a benchmark.
func TestSources(t *testing.T) {
	src, err := Sources()
	require.NoError(t, err)
	read := func(path string) string {
		data, err := fs.ReadFile(src, path)
		require.NoError(t, err, path)
		return string(data)
	}
	require.Contains(t, read("main/lib/field/field.zkc"), "fn field_op<ram>(")
	require.Contains(t, read("main/common/constants.zkc"), "const FIELD_OP_SYSCALL:u8 = 0xF0\n")
	interpreter := read("main/riscv/interpreter.zkc")
	require.Equal(t, 1, strings.Count(interpreter, "include \"../lib/field/field.zkc\"\n"))
	require.Less(t, strings.Index(interpreter, "case FIELD_OP_SYSCALL:"), strings.Index(interpreter, "unsupported system call"),
		"the ECALL case comes before the default")

	opts, err := CompileOptions(Baseline)
	require.NoError(t, err)
	require.Empty(t, opts)
	opts, err = CompileOptions(FieldOp)
	require.NoError(t, err)
	require.Len(t, opts, 1)
	_, err = CompileOptions("other")
	require.Error(t, err)
}
