package stats_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/embedded"
	"github.com/LFDT-Lineth/lineth-monorepo/arithmetization/gopkg/predecoding"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/messagebus"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/stats"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver"
	minimalelf "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/minimal-elf"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// statsOutEnv names the directory [TestRecorder_MinimalELF] writes its CSV
// files to. Unset, they go to a temporary directory removed after the test.
const statsOutEnv = "PROVER_STATS_OUT"

// TestRecorder_MinimalELF records the compilation of the embedded R5
// arithmetization, sizes its modules with the trace of the all-in-one minimal
// ELF, and writes the steps, modules and columns CSV files to $PROVER_STATS_OUT:
//
//	PROVER_STATS_OUT=$PWD/stats go test ./wiop/compilers/stats -run MinimalELF -v
//
// The cells are those of this one small trace: most dynamic modules are at
// their minimum size, and the static tables dominate.
func TestRecorder_MinimalELF(t *testing.T) {
	binf, err := embedded.CompiledBinaryFile()
	require.NoError(t, err, "compiling the embedded R5 arithmetization")
	serialized, err := binf.MarshalBinary()
	require.NoError(t, err, "serializing the R5 arithmetization")

	// The zkc driver puts its bus columns in round 0, which shared randomness
	// rejects (see #4020): the pipeline zkcdriver's tests compile with.
	sys := wiop.NewSystemf("r5")
	driver := zkcdriver.NewZkCDriver(sys, zkcdriver.Settings{}, bytes.NewReader(serialized))
	rec := stats.NewRecorder(sys)
	opts := append([]compilers.Option{compilers.ConfigureMessageBus(messagebus.WithoutSharedRandomness())},
		rec.Options()...)
	require.NoError(t, compilers.CompileFull(sys, opts...), "compiling the R5 System")

	sizes := minimalELFSizes(t, driver, sys)

	zkcNames := zkcdriver.ZkcColumnNames(sys)
	for _, col := range rec.Columns() {
		if col.Step == 0 {
			assert.Contains(t, zkcNames, col.Context.ID, "the input column %s comes from zkc", col.Context.Path())
		}
	}
	steps := rec.Steps()
	last := steps[len(steps)-1]
	require.Equal(t, compilers.PCS.String(), last.Name, "the last step is the PCS")
	for k, q := range last.Queries {
		assert.Zero(t, q.Unreduced, "the pipeline reduces every %s", stats.Kind(k))
	}

	dir := os.Getenv(statsOutEnv)
	if dir == "" {
		dir = t.TempDir()
	}
	source := func(col *wiop.Column) string { return zkcNames[col.Context.ID] }
	writeFile(t, filepath.Join(dir, "steps.csv"), func(f *os.File) error { return rec.WriteStepsCSV(f, sizes) })
	writeFile(t, filepath.Join(dir, "modules.csv"), func(f *os.File) error { return rec.WriteModulesCSV(f, sizes) })
	writeFile(t, filepath.Join(dir, "columns.csv"), func(f *os.File) error {
		return rec.WriteColumnsCSV(f, sizes, source)
	})

	var stepsCSV bytes.Buffer
	require.NoError(t, rec.WriteStepsCSV(&stepsCSV, sizes), "writing the steps")
	lines := readCSV(t, &stepsCSV)
	assert.Equal(t, committedWidth(sys), atoi(t, lines[len(lines)-1][widthField]),
		"the width is the felts of a row of the committed columns")
	for _, line := range lines {
		t.Logf("%-26s %8s ms  +%5s columns  +%6s width  +%11s cells",
			line[stepField], line["pass_ms"], line["columns_added"], line["width_added"], line["cells_added"])
	}
}

// minimalELFSizes traces the all-in-one minimal ELF with driver and returns the
// sizes of the dynamic modules of sys in a proof of it. sys must be compiled:
// the trace is padded to the minimum sizes of its modules. The driver puts the
// whole trace in round 0, so assigning it to a fresh runtime sizes every
// dynamic module, without running any prover action.
func minimalELFSizes(t *testing.T, driver *zkcdriver.ZkCDriver, sys *wiop.System) map[int]int {
	t.Helper()
	elf, _ := minimalelf.AllInOneElfProgram()
	inputs, err := predecoding.PrepareInputs(elf, nil)
	require.NoError(t, err, "preparing the ELF inputs")
	trace, err := driver.TryTraceZkcInputs(&zkcdriver.PreReadInputs{Inputs: inputs})
	require.NoError(t, err, "tracing the ELF")
	require.Equal(t, uint(1), trace.Len(), "an unsharded trace has one shard")
	shard, errs := trace.Get(0)
	require.Empty(t, errs, "expanding the shard")

	rt := wiop.NewRuntime(sys)
	driver.AssignTraceShard(rt, shard.Unwrap(), field.Octuplet{})
	return stats.RuntimeSizes(rt)
}

// writeFile creates path and writes it with write.
func writeFile(t *testing.T, path string, write func(*os.File) error) {
	t.Helper()
	f, err := os.Create(path) //nolint:gosec // G703: test-controlled path
	require.NoError(t, err, "creating %s", path)
	require.NoError(t, write(f), "writing %s", path)
	require.NoError(t, f.Close(), "closing %s", path)
	t.Logf("wrote %s", path)
}
