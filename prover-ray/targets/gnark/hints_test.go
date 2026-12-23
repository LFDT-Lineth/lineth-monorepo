package gnark

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	cs "github.com/consensys/gnark/constraint/bn254"
	"github.com/consensys/gnark/constraint/solver"
	"github.com/consensys/gnark/test/unsafekzg"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const freshHintTestDirEnv = "PROVER_RAY_GNARK_FRESH_HINT_DIR"

func bnPackedStandInSystem(t *testing.T) *wiop.System {
	t.Helper()
	sys, err := devmode.NewSystem(compilers.ConfigurePCS(
		pcs.WithRSBlowup(pcs.RSParamsBlowup2.Blowup),
		pcs.WithFRINumQueries(1),
		pcs.WithMerkleHash(fri.MerkleHashBNPacked),
		pcs.WithOptimalMerkleCap(),
	))
	require.NoError(t, err)
	return sys
}

// TestHints checks that hints lists every hint of this repository that the
// wrapper circuit uses (for both Koala and BN-packed Merkle hashes).
func TestHints(t *testing.T) {
	systems := map[string]*wiop.System{
		"koala-merkle": func() *wiop.System {
			sys, err := devmode.NewSystem(compilers.ConfigurePCS(
				pcs.WithFRINumQueries(1),
				pcs.WithOptimalMerkleCap(),
			))
			require.NoError(t, err)
			return sys
		}(),
		"bn-packed-merkle": bnPackedStandInSystem(t),
	}

	listed := map[solver.HintID]bool{}
	for _, h := range hints() {
		listed[solver.GetHintID(h)] = true
	}

	for name, sys := range systems {
		t.Run(name, func(t *testing.T) {
			ccs, err := Compile(sys)
			require.NoError(t, err)

			for id, hintName := range ccs.(*cs.SparseR1CS).MHintsDependencies {
				if strings.HasPrefix(hintName, "github.com/LFDT-Lineth/lineth-monorepo/") {
					assert.True(t, listed[id], "hint %s is not in hints()", hintName)
				} else {
					assert.NotNil(t, solver.GetRegisteredHint(id), "hint %s is not registered", hintName)
				}
			}
		})
	}
}

// TestLoadAndProve_FreshProcess writes a compiled wrapper .ccs and .pk (using
// the production BN-packed Merkle hash) and then spawns a fresh OS process
// that never calls Compile: it only loads .ccs and .pk from disk and proves.
// Any hint that is registered only during frontend.Compile fails here.
func TestLoadAndProve_FreshProcess(t *testing.T) {
	sys := bnPackedStandInSystem(t)
	ccs, err := Compile(sys)
	require.NoError(t, err)
	srs, srsLagrange, err := unsafekzg.NewSRS(ccs, unsafekzg.WithToxicSeed([]byte("fresh-hint-test")))
	require.NoError(t, err)
	w, err := Setup(sys, ccs, srs, srsLagrange)
	require.NoError(t, err)

	dir := t.TempDir()
	_, err = WriteCircuit(filepath.Join(dir, "wrapper.ccs"), w.CCS())
	require.NoError(t, err)
	_, err = WriteProvingKey(filepath.Join(dir, "wrapper.pk"), w.ProvingKey())
	require.NoError(t, err)

	cmd := exec.Command(os.Args[0], "-test.run=^TestLoadAndProve_FreshProcessHelper$", "-test.v") //nolint:gosec // re-exec test binary
	cmd.Env = append(os.Environ(), freshHintTestDirEnv+"="+dir)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "fresh-process load+prove failed:\n%s", string(out))
}

// TestLoadAndProve_FreshProcessHelper is the subprocess entry point for
// [TestLoadAndProve_FreshProcess]. It never calls [Compile].
func TestLoadAndProve_FreshProcessHelper(t *testing.T) {
	dir := os.Getenv(freshHintTestDirEnv)
	if dir == "" {
		t.Skip("helper subprocess for TestLoadAndProve_FreshProcess")
	}

	sys := bnPackedStandInSystem(t)
	w, err := LoadWrapperFiles(
		sys,
		filepath.Join(dir, "wrapper.ccs"),
		filepath.Join(dir, "wrapper.pk"),
		"",
		"",
	)
	require.NoError(t, err)

	// Verify every hint referenced by the deserialized .ccs is already
	// registered before solving (without Compile ever having run).
	for id, hintName := range w.CCS().(*cs.SparseR1CS).MHintsDependencies {
		assert.NotNil(t, solver.GetRegisteredHint(id), "hint %s was not registered before loading .ccs", hintName)
	}

	in := make(wiop.PublicInput, devmode.NumPublicInputs)
	for i := range in {
		in[i] = field.ElemFromBase(field.NewElement(uint64(i)))
	}
	proof, pub, err := devmode.Prove(sys, in)
	require.NoError(t, err)

	_, err = w.Prove(proof, pub)
	require.NoError(t, err, "proving from deserialized .ccs and .pk in a fresh process must succeed")
}
