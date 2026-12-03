// Package fieldopair compiles the R5 arithmetization with the field accelerator
// of arithmetization PR #4495 plugged in, for the benchmarks that compare it
// with the pinned arithmetization. It is not used by production code.
//
// The sources are the pinned arithmetization's (arithmetization/src MainDir)
// with, as in b85f64a557 (the arithmetization PR #4498 pins, whose main/ is
// the pinned one plus the accelerator): lib/field/field.zkc (field.zkc here,
// copied from b85f64a557), its include and its ECALL case in the interpreter,
// and the ECALL number FIELD_OP_SYSCALL (0xF0). A guest calls it through
// lineth_zkvm_field_op_{256,384} (riscv-guests/lineth_accelerators/src/field.zig),
// which Constantine uses when built with CTT_EXTERN_FIELD_ACCEL.
//
// prover-ray proves it with the `hint_` native modules of zkcdriver (#4498):
// without them zkcdriver.NewZkCDriver panics on this AIR.
package fieldopair

import (
	_ "embed"
	"fmt"
	"io/fs"
	"strings"
	"testing/fstest"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	arithsrc "github.com/LFDT-Lineth/lineth-monorepo/arithmetization/src"
)

// fieldZkc is lib/field/field.zkc of b85f64a557.
//
//go:embed field.zkc
var fieldZkc []byte

// Baseline and FieldOp are the names of the two AIRs.
const (
	Baseline = "baseline" // the pinned arithmetization
	FieldOp  = "field-op" // the same with the field accelerator
)

// CompileOptions returns the [embedded.CompiledBinaryFile] options of the AIR
// named air: none for [Baseline], the root filesystem of [Sources] for
// [FieldOp].
func CompileOptions(air string) ([]embedded.CompileOption, error) {
	switch air {
	case Baseline:
		return nil, nil
	case FieldOp:
		src, err := Sources()
		if err != nil {
			return nil, err
		}
		return []embedded.CompileOption{embedded.WithRootFS(src)}, nil
	}
	return nil, fmt.Errorf("fieldopair: unknown AIR %q, want %s or %s", air, Baseline, FieldOp)
}

// Sources returns the pinned arithmetization's sources with the field
// accelerator plugged in.
func Sources() (fs.FS, error) {
	src := fstest.MapFS{}
	err := fs.WalkDir(arithsrc.MainDir, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := fs.ReadFile(arithsrc.MainDir, path)
		src[path] = &fstest.MapFile{Data: data}
		return err
	})
	if err != nil {
		return nil, err
	}
	src["main/lib/field/field.zkc"] = &fstest.MapFile{Data: fieldZkc}

	// insert adds text after (or before) the one occurrence of anchor in file.
	insert := func(file, anchor, text string, before bool) error {
		f, ok := src[file]
		if !ok || strings.Count(string(f.Data), anchor) != 1 {
			return fmt.Errorf("fieldopair: %s: want one %q", file, anchor)
		}
		with := anchor + text
		if before {
			with = text + anchor
		}
		f.Data = []byte(strings.Replace(string(f.Data), anchor, with, 1))
		return nil
	}
	const interpreter = "main/riscv/interpreter.zkc"
	if err := insert("main/common/constants.zkc", "const WRITE_SYSCALL:u8 = 64\n",
		"// Lineth field accelerator (lib/field/field.zkc). Not a Linux syscall number.\n"+
			"const FIELD_OP_SYSCALL:u8 = 0xF0\n", false); err != nil {
		return nil, err
	}
	if err := insert(interpreter, "include \"ram/print.zkc\"\n", "include \"../lib/field/field.zkc\"\n", false); err != nil {
		return nil, err
	}
	if err := insert(interpreter, "        default: {\n            fail \"unsupported system call (%d)\", call_num\n",
		"        case FIELD_OP_SYSCALL: {\n"+
			"            // a0 = op, a1 = field, a2 = out, a3 = a, a4 = b; status back in a0\n"+
			"            var status:u1 = field_op(a0 as u2, a1 as u4, a2 as Address, registers[13] as Address, registers[14] as Address)\n"+
			"            registers[10] = status as DoubleWord\n"+
			"            new_pc = (pc + 4) as Address\n"+
			"        }\n", true); err != nil {
		return nil, err
	}
	return src, nil
}
