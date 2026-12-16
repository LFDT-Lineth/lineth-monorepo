package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/assets"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	cmdGenerateVerifierAssets = "generate-verifier-assets"
	flagTarget                = "--target"
	flagOutput                = "--output"
)

func TestRunGenerateVerifierAssets_Flags(t *testing.T) {
	dir := t.TempDir()

	t.Run("missing target", func(t *testing.T) {
		err := runGenerateVerifierAssets([]string{flagOutput, dir})
		require.ErrorContains(t, err, "--target is required")
		assert.Equal(t, 1, exitCodeFor(err))
	})

	t.Run("unknown target", func(t *testing.T) {
		err := runGenerateVerifierAssets([]string{flagTarget, "bogus", flagOutput, dir})
		require.Error(t, err)
		assert.Equal(t, 1, exitCodeFor(err))
	})

	t.Run("missing output", func(t *testing.T) {
		err := runGenerateVerifierAssets([]string{flagTarget, string(targets.Zig)})
		require.ErrorContains(t, err, "--output is required")
		assert.Equal(t, 1, exitCodeFor(err))
	})

	t.Run("unexpected positional arguments", func(t *testing.T) {
		err := runGenerateVerifierAssets([]string{flagTarget, string(targets.Zig), flagOutput, dir, "extra"})
		require.ErrorContains(t, err, "unexpected arguments")
		assert.Equal(t, 1, exitCodeFor(err))
	})

	t.Run("rejects test and unsupported modes", func(t *testing.T) {
		for _, mode := range []string{"test", string(backend.ProverModeDevMock), string(backend.ProverModeDevZkVM), "bogus"} {
			err := runGenerateVerifierAssets([]string{
				flagTarget, string(targets.Zig),
				flagMode, mode,
				flagOutput, dir,
			})
			require.Error(t, err, "mode %q must be rejected", mode)
			assert.Equal(t, 1, exitCodeFor(err))
		}
	})

	t.Run("full gnark returns ErrNotImplemented with exit code 2", func(t *testing.T) {
		err := run([]string{cmdGenerateVerifierAssets, flagTarget, string(targets.Gnark), flagOutput, dir})
		require.ErrorIs(t, err, backend.ErrNotImplemented)
		assert.Equal(t, 2, exitCodeFor(err))
	})
}

// TestBinary_GenerateVerifierAssets builds a stamped prover binary and verifies
// `prover generate-verifier-assets` end-to-end as a subprocess:
//   - `--target gnark --mode full` exits with code 2 (not implemented yet)
//   - `--target zig --mode dev-partial` and `--target gnark --mode dev-partial`
//     are byte-identical across separate runs and carry the stamped
//     provingSystem and matching systemDigest.
func TestBinary_GenerateVerifierAssets(t *testing.T) {
	_, err := exec.LookPath("go")
	require.NoError(t, err, "go toolchain required")

	tmp := t.TempDir()
	const (
		stampedVer    = "releases/prover-ray/v1.8.2"
		stampedCommit = "0123456789abcdef0123456789abcdef01234567"
	)

	bin := filepath.Join(tmp, "prover-assets")
	ldflags := "-X main.version=" + stampedVer + " -X main.commit=" + stampedCommit
	out, err := exec.Command("go", "build", "-trimpath", "-ldflags", ldflags, "-o", bin, ".").CombinedOutput() //nolint:gosec // test build
	require.NoError(t, err, "building prover binary failed: %s", string(out))

	// Exit code 2 for --target gnark --mode full.
	t.Run("full gnark exits with code 2", func(t *testing.T) {
		cmd := exec.Command(bin, cmdGenerateVerifierAssets, flagTarget, string(targets.Gnark), flagOutput, filepath.Join(tmp, "unimpl")) //nolint:gosec // test binary
		err := cmd.Run()
		var exitErr *exec.ExitError
		require.True(t, errors.As(err, &exitErr), "expected ExitError, got %v", err)
		assert.Equal(t, 2, exitErr.ExitCode())
	})

	// Exit code 1 for usage errors.
	t.Run("usage error exits with code 1", func(t *testing.T) {
		cmd := exec.Command(bin, cmdGenerateVerifierAssets, flagTarget, string(targets.Zig)) //nolint:gosec // test binary
		err := cmd.Run()
		var exitErr *exec.ExitError
		require.True(t, errors.As(err, &exitErr), "expected ExitError, got %v", err)
		assert.Equal(t, 1, exitErr.ExitCode())
	})

	// Determinism across two separate subprocesses for dev-partial zig & gnark.
	for _, target := range []targets.Target{targets.Zig, targets.Gnark} {
		t.Run("dev-partial "+string(target)+" deterministic", func(t *testing.T) {
			dir1 := filepath.Join(tmp, string(target)+"-1")
			dir2 := filepath.Join(tmp, string(target)+"-2")
			for _, dir := range []string{dir1, dir2} {
				out, err := exec.Command( //nolint:gosec // test binary
					bin, cmdGenerateVerifierAssets,
					flagTarget, string(target),
					flagMode, string(backend.ProverModeDevPartial),
					flagOutput, dir,
				).CombinedOutput()
				require.NoError(t, err, "generate-verifier-assets failed: %s", string(out))
			}

			e1, err := os.ReadDir(dir1)
			require.NoError(t, err)
			e2, err := os.ReadDir(dir2)
			require.NoError(t, err)
			require.Len(t, e1, len(e2))
			for i := range e1 {
				require.Equal(t, e1[i].Name(), e2[i].Name())
				b1, err := os.ReadFile(filepath.Join(dir1, e1[i].Name()))
				require.NoError(t, err)
				b2, err := os.ReadFile(filepath.Join(dir2, e2[i].Name()))
				require.NoError(t, err)
				assert.Equal(t, b1, b2, "file %s must be byte-identical across subprocess runs", e1[i].Name())
			}

			rawManifest, err := os.ReadFile(filepath.Join(dir1, assets.ManifestFileName(string(backend.ProverModeDevPartial), target)))
			require.NoError(t, err)
			var m assets.Manifest
			require.NoError(t, json.Unmarshal(rawManifest, &m))
			assert.Equal(t, assets.Schema, m.Schema)
			assert.Equal(t, stampedVer, m.ProvingSystem)
			assert.Equal(t, string(backend.ProverModeDevPartial), m.Mode)
			assert.Equal(t, string(target), m.Target)
			assert.True(t, strings.HasPrefix(m.SystemDigest, "sha256:"))

			if target == targets.Zig {
				zigRaw, err := os.ReadFile(filepath.Join(dir1, assets.ZigSystemFileName(string(backend.ProverModeDevPartial))))
				require.NoError(t, err)
				firstLine, _, _ := strings.Cut(string(zigRaw), "\n")
				assert.Contains(t, firstLine, stampedVer)
				assert.Contains(t, firstLine, m.SystemDigest)
			}
		})
	}
}
