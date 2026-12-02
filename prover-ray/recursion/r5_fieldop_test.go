package recursion_test

// The recursion cost of the field accelerator: the recursion machine verifying
// an R5 shard proof, built over the R5 shard system without and with the field
// accelerator AIR (arithmetization PR #4495), and the time it takes to build,
// execute, trace and prove.

import (
	"bytes"
	"cmp"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/predecoding"
	arithsrc "github.com/LFDT-Lineth/lineth-monorepo/arithmetization/src"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/messagebus"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	minimalelf "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/minimal-elf"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/stretchr/testify/require"
)

const (
	// r5RecursionEnv runs TestR5Recursion_FieldOp. Heavy: a verifier of an R5
	// proof is a program of 2^20-row chips.
	r5RecursionEnv = "R5_RECURSION"
	// r5AIREnv is the comma list of the AIRs to run, in order: "baseline"
	// (the pinned arithmetization) and "field-op" (with the field
	// accelerator). Default: both.
	r5AIREnv = "R5_AIR"
	// r5SlotsEnv is the number of verifiers in the program, all of the same
	// proof: a number, or "max" for the most that fit, per AIR (default 1).
	r5SlotsEnv = "R5_RECURSION_SLOTS"
	// r5ShardSize is the production shard size. The guest fits in one shard.
	r5ShardSize = 500_000
	// r5MaxRows is the most rows a chip can have: the 2^22 committable at RS
	// blowup 2.
	r5MaxRows = 1 << 22
)

// r5AIRs are the AIRs TestR5Recursion_FieldOp can run, by R5_AIR name.
var r5AIRs = map[string]func() ([]embedded.CompileOption, error){
	"baseline": func() ([]embedded.CompileOption, error) { return nil, nil },
	"field-op": func() ([]embedded.CompileOption, error) {
		src, err := fieldOpSources()
		return []embedded.CompileOption{embedded.WithRootFS(src)}, err
	},
}

// r5Recursion is what TestR5Recursion_FieldOp measures for one AIR.
type r5Recursion struct {
	air string
	// The R5 shard system: its committed columns and opened width (felts per
	// row: a base column is 1, an extension column 6).
	columns, width int
	// One verifier: its input cells, and the most verifiers a program holds,
	// limited by the chip with the most rows.
	inputs, maxSlots int
	limiter          string
	limiterRows      int
	// The program of slots verifiers.
	slots                                          int
	build, in, exec, trace, prove, verify, shardPv time.Duration
}

// TestR5Recursion_FieldOp builds the recursion program verifying R5 shard
// proofs over the R5 shard system of each AIR of R5_AIR: the pinned
// arithmetization ("baseline") and the same with the field accelerator
// ("field-op"). It times each step of one recursion proof: build (NewVerifier
// and Compile, once per program), inputs (laying out the shard proof), exec
// (running the instructions), trace (the witness columns), prove and verify.
// R5_RECURSION_SLOTS sets the verifiers per program.
//
// The shard proof is of the all-in-one minimal ELF, which does not call the
// accelerator: the verifier's cost depends on the system, not on the trace
// (the opening is size-oblivious). As in the node programs, the shard system
// and the program are compiled size-oblivious, and the shard system drops
// risc5.ProgramVKChecker, which the in-machine verifier does not support yet
// (8 equality checks: negligible).
//
//	R5_RECURSION=1 R5_AIR=baseline R5_RECURSION_SLOTS=max go test ./recursion -run '^TestR5Recursion_FieldOp$' -v -timeout 0
//	R5_RECURSION=1 R5_AIR=field-op R5_RECURSION_SLOTS=max go test ./recursion -run '^TestR5Recursion_FieldOp$' -v -timeout 0
func TestR5Recursion_FieldOp(t *testing.T) {
	if os.Getenv(r5RecursionEnv) == "" {
		t.Skip("set " + r5RecursionEnv + "=1 to run (heavy: proves a recursion program of 2^20-row chips)")
	}
	slots := 1 // 0 for "max"
	if s := os.Getenv(r5SlotsEnv); s == "max" {
		slots = 0
	} else if s != "" {
		var err error
		slots, err = strconv.Atoi(s)
		require.NoError(t, err, "parsing "+r5SlotsEnv)
		require.Positive(t, slots, r5SlotsEnv)
	}
	airs := []string{"baseline", "field-op"}
	if s := os.Getenv(r5AIREnv); s != "" {
		airs = strings.Split(s, ",")
	}

	var results []r5Recursion
	for _, air := range airs {
		opts, ok := r5AIRs[air]
		require.True(t, ok, "%s: unknown AIR %q, want baseline or field-op", r5AIREnv, air)
		compileOpts, err := opts()
		require.NoError(t, err, "the %s sources", air)
		binf, err := embedded.CompiledBinaryFile(compileOpts...)
		require.NoError(t, err, "compiling the %s AIR", air)
		res := measureR5Recursion(t, air, binf, slots)
		results = append(results, res)
		t.Logf("%s: %d committed columns, W = %d; one verifier: %d input cells, at most %d per program (%s, %d rows); "+
			"%d slots: build %s, inputs %s, exec %s, trace %s, prove %s, verify %s",
			res.air, res.columns, res.width, res.inputs, res.maxSlots, res.limiter, res.limiterRows,
			res.slots, sec(res.build), sec(res.in), sec(res.exec), sec(res.trace), sec(res.prove), sec(res.verify))
		runtime.GC()
	}
	t.Logf("recursion of R5 shard proofs:\n%s", r5RecursionTable(results))
}

// fieldOpSources returns the pinned arithmetization's sources with the field
// accelerator of PR #4495 plugged in, as in b85f64a557 (the arithmetization
// PR #4498 pins, whose main/ is the pinned one plus the accelerator):
// lib/field/field.zkc (testdata/fieldop, copied from b85f64a557), its include
// and ECALL case in the interpreter, and the ECALL number.
func fieldOpSources() (fs.FS, error) {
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
	fieldZkc, err := os.ReadFile("testdata/fieldop/field.zkc")
	if err != nil {
		return nil, err
	}
	src["main/lib/field/field.zkc"] = &fstest.MapFile{Data: fieldZkc}

	// insert adds text after (or before) the one occurrence of anchor in file.
	insert := func(file, anchor, text string, before bool) error {
		f, ok := src[file]
		if !ok || strings.Count(string(f.Data), anchor) != 1 {
			return fmt.Errorf("%s: want one %q", file, anchor)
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

// measureR5Recursion proves one shard of the minimal ELF on the R5 system of
// binf, then builds the program of slots verifiers of it (the most that fit
// if 0), and proves it.
func measureR5Recursion(t *testing.T, air string, binf *embedded.BinaryFile, slots int) r5Recursion {
	t.Helper()
	res := r5Recursion{air: air}

	// The R5 shard system, as backend builds it, size-oblivious.
	bin, err := binf.MarshalBinary()
	require.NoError(t, err)
	sys := wiop.NewSystemf("lineth-riscv")
	sys.NewRound()
	driver := zkcdriver.NewZkCDriver(sys, zkcdriver.Settings{TraceRound: 1, ShardSize: r5ShardSize}, bytes.NewReader(bin))
	risc5.RegisterPublicInputs(sys)
	require.NoError(t, compilers.CompileFull(sys,
		compilers.ConfigureMessageBus(messagebus.WithoutSharedRandomness()),
		compilers.ConfigurePCS(pcs.WithSizeOblivious())))
	risc5.CheckPublicInputs(sys)
	for _, r := range sys.Rounds {
		r.VerifierActions = slices.DeleteFunc(r.VerifierActions, func(a wiop.VerifierAction) bool {
			_, ok := a.(*risc5.ProgramVKChecker)
			return ok
		})
	}
	for _, b := range pcs.CommittedBatches(sys) {
		for _, col := range b.Round.Columns {
			res.columns++
			res.width++
			if col.IsExtension {
				res.width += 5
			}
		}
	}

	// One shard proof.
	elf, _ := minimalelf.AllInOneElfProgram()
	guestInputs, err := predecoding.PrepareInputs(elf, nil)
	require.NoError(t, err)
	lazy, err := driver.TryTraceZkcInputs(&zkcdriver.PreReadInputs{Inputs: guestInputs})
	require.NoError(t, err)
	require.EqualValues(t, 1, lazy.Len(), "the minimal ELF should fit in one shard")
	shard, errs := lazy.Get(0)
	require.Empty(t, errs)
	var (
		proof wiop.Proof
		pub   wiop.PublicInput
	)
	res.shardPv = timed(func() {
		proof, pub = sys.Prove(func(rt *wiop.Runtime) { driver.AssignTraceShard(rt, shard.Unwrap(), field.Octuplet{}) })
	})
	require.NoError(t, sys.Verify(proof, pub), "the shard proof")

	// The program of the verifiers of the shard proof.
	var (
		m  = &recursion.Machine{}
		vs []*recursion.Verifier
		p  *recursion.Program
	)
	res.build = timed(func() {
		for len(vs) == 0 || len(vs) < res.slots {
			v, err := recursion.NewVerifier(m, sys)
			require.NoError(t, err)
			vs = append(vs, v)
			if len(vs) == 1 {
				res.inputs = m.NumInputs()
				res.maxSlots, res.limiter, res.limiterRows = maxSlots(m.ChipRows())
				res.slots = cmp.Or(slots, res.maxSlots)
			}
		}
		p, err = m.Compile(compilers.ConfigurePCS(pcs.WithSizeOblivious()))
		require.NoError(t, err)
	})

	var (
		in     []recursion.Cell
		run    *recursion.Run
		rProof wiop.Proof
		rPub   wiop.PublicInput
	)
	res.in = timed(func() {
		for _, v := range vs {
			cells, err := v.Inputs(proof, pub)
			require.NoError(t, err)
			in = append(in, cells...)
		}
	})
	res.exec = timed(func() {
		run, err = p.Exec(in)
		require.NoError(t, err)
	})
	res.trace = timed(func() { require.NoError(t, p.Trace(run)) })
	res.prove = timed(func() { rProof, rPub = p.Prove(run) })
	res.verify = timed(func() { require.NoError(t, p.Verify(rProof, rPub)) })
	return res
}

// maxSlots returns the most verifiers of rows (the rows per chip of one) a
// program holds, and the chip that limits it.
func maxSlots(rows map[string]int) (n int, chip string, chipRows int) {
	for name, r := range rows {
		if r > chipRows {
			chip, chipRows = name, r
		}
	}
	return r5MaxRows / max(chipRows, 1), chip, chipRows
}

// timed returns the time f takes, after a collection so that it does not pay
// for the garbage of the steps before it.
func timed(f func()) time.Duration {
	runtime.GC()
	start := time.Now()
	f()
	return time.Since(start)
}

func sec(d time.Duration) string { return fmt.Sprintf("%.2f s", d.Seconds()) }

// r5RecursionTable renders the results as a Markdown table, with the change
// from the first for the others.
func r5RecursionTable(results []r5Recursion) string {
	var b strings.Builder
	b.WriteString("| AIR | committed cols | W | verifier inputs | max verifiers (limit) | slots | shard prove | build | inputs | exec | trace | prove | verify |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	b0 := results[0]
	for i, r := range results {
		n := func(v, base int) string {
			if i == 0 || base == 0 {
				return strconv.Itoa(v)
			}
			return fmt.Sprintf("%d (%+.0f%%)", v, 100*float64(v-base)/float64(base))
		}
		d := func(v, base time.Duration) string {
			if i == 0 || base == 0 {
				return sec(v)
			}
			return fmt.Sprintf("%s (%+.0f%%)", sec(v), 100*(v.Seconds()-base.Seconds())/base.Seconds())
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %d (%s %d rows) | %d | %s | %s | %s | %s | %s | %s | %s |\n",
			r.air, n(r.columns, b0.columns), n(r.width, b0.width), n(r.inputs, b0.inputs),
			r.maxSlots, r.limiter, r.limiterRows, r.slots, sec(r.shardPv),
			d(r.build, b0.build), d(r.in, b0.in), d(r.exec, b0.exec),
			d(r.trace, b0.trace), d(r.prove, b0.prove), d(r.verify, b0.verify))
	}
	return b.String()
}
