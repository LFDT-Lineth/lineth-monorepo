package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/assets"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/config"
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
		err := runGenerateVerifierAssets([]string{flagTarget, "unknown-target", flagOutput, dir})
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
		for _, mode := range []string{"test", string(backend.ProverModeDevMock), string(backend.ProverModeDevZkVM), "unknown-mode"} {
			err := runGenerateVerifierAssets([]string{
				flagTarget, string(targets.Zig),
				flagMode, mode,
				flagOutput, dir,
			})
			require.Error(t, err, "mode %q must be rejected", mode)
			assert.Equal(t, 1, exitCodeFor(err))
		}
	})

	t.Run("full gnark without srs or proving-key returns usage error", func(t *testing.T) {
		err := run([]string{cmdGenerateVerifierAssets, flagTarget, string(targets.Gnark), flagOutput, dir})
		require.ErrorContains(t, err, "--srs or --proving-key is required")
		assert.Equal(t, 1, exitCodeFor(err))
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

	// Exit code 1 for --target gnark --mode full without --srs or --proving-key.
	t.Run("full gnark without srs exits with code 1", func(t *testing.T) {
		cmd := exec.Command(bin, cmdGenerateVerifierAssets, flagTarget, string(targets.Gnark), flagOutput, filepath.Join(tmp, "missing-srs")) //nolint:gosec // test binary
		err := cmd.Run()
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr)
		assert.Equal(t, 1, exitErr.ExitCode())
	})

	// Exit code 1 for usage errors.
	t.Run("usage error exits with code 1", func(t *testing.T) {
		cmd := exec.Command(bin, cmdGenerateVerifierAssets, flagTarget, string(targets.Zig)) //nolint:gosec // test binary
		err := cmd.Run()
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr)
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

	// --proving-key derives only .vk and _verifier.sol with source="proving-key".
	t.Run("full gnark from proving-key", func(t *testing.T) {
		pkDir := filepath.Join(tmp, "pk-src")
		out, err := exec.Command( //nolint:gosec // test binary
			bin, cmdGenerateVerifierAssets,
			flagTarget, string(targets.Gnark),
			flagMode, string(backend.ProverModeDevPartial),
			flagOutput, pkDir,
		).CombinedOutput()
		require.NoError(t, err, "dev-partial gnark failed: %s", string(out))
		_, srcPKName, _, _ := assets.GnarkFileNames(string(backend.ProverModeDevPartial))

		derivedDir := filepath.Join(tmp, "pk-derived")
		out, err = exec.Command( //nolint:gosec // test binary
			bin, cmdGenerateVerifierAssets,
			flagTarget, string(targets.Gnark),
			flagMode, string(backend.ProverModeFull),
			"--proving-key", filepath.Join(pkDir, srcPKName),
			flagOutput, derivedDir,
		).CombinedOutput()
		require.NoError(t, err, "--proving-key failed: %s", string(out))

		rawManifest, err := os.ReadFile(filepath.Join(derivedDir, assets.ManifestFileName(string(backend.ProverModeFull), targets.Gnark)))
		require.NoError(t, err)
		var m assets.Manifest
		require.NoError(t, json.Unmarshal(rawManifest, &m))
		assert.Equal(t, assets.SourceProvingKey, m.Source)
		assert.Nil(t, m.SRS)
		assert.Len(t, m.Files, 2)
		assert.Equal(t, stampedVer, m.ProvingSystem)
	})
}

func TestStartupRefusesInvalidGnarkAssets(t *testing.T) {
	mode := string(backend.ProverModeDevPartial)
	manifestName := assets.ManifestFileName(mode, targets.Gnark)
	ccsName, pkName, _, _ := assets.GnarkFileNames(mode)

	makeConfig := func(t *testing.T, assetsDir string) (*config.Config, string) {
		t.Helper()
		guestsDir := t.TempDir()
		reqDir := t.TempDir()
		cfgPath := filepath.Join(t.TempDir(), "prover.toml")
		body := `
version = "t"
guests_dir = "` + guestsDir + `"
assets_dir = "` + assetsDir + `"

[execution]
prover_mode = "dev-mock"
requests_root_dir = "` + reqDir + `"

[aggregation]
prover_mode = "` + mode + `"
requests_root_dir = "` + reqDir + `"
`
		require.NoError(t, os.WriteFile(cfgPath, []byte(body), 0o600))
		cfg, err := config.NewConfigFromFile(cfgPath)
		require.NoError(t, err)
		return cfg, cfgPath
	}

	makeAssets := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		_, err := assets.Generate(mode, targets.Gnark, dir, assets.GenerateOptions{})
		require.NoError(t, err)
		return dir
	}

	t.Run("valid assets accepted by adapter and worker", func(t *testing.T) {
		dir := makeAssets(t)
		cfg, cfgPath := makeConfig(t, dir)
		queues, err := pipelineQueues(cfg, cfgPath)
		require.NoError(t, err)
		assert.Len(t, queues, 2)

		p, ok := pipelineFor(cfg, backend.ProofTypeRollupAggregation)
		require.True(t, ok)
		_, core, err := buildRunner(cfg.Version, backend.ProofTypeRollupAggregation, p)
		require.NoError(t, err)
		require.NoError(t, core.Close())
	})

	cases := map[string]struct {
		mutate   func(t *testing.T, dir string) (offendingPath string)
		wantText string
	}{
		"missing manifest": {
			mutate: func(t *testing.T, dir string) string {
				t.Helper()
				p := filepath.Join(dir, manifestName)
				require.NoError(t, os.Remove(p))
				return p
			},
		},
		"wrong systemDigest": {
			mutate: func(t *testing.T, dir string) string {
				t.Helper()
				p := filepath.Join(dir, manifestName)
				raw, err := os.ReadFile(p)
				require.NoError(t, err)
				var m assets.Manifest
				require.NoError(t, json.Unmarshal(raw, &m))
				m.SystemDigest = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
				out, err := json.Marshal(m)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(p, out, 0o600))
				return p
			},
			wantText: "systemDigest",
		},
		"tampered ccs": {
			mutate: func(t *testing.T, dir string) string {
				t.Helper()
				p := filepath.Join(dir, ccsName)
				raw, err := os.ReadFile(p)
				require.NoError(t, err)
				raw[0] ^= 0xff
				require.NoError(t, os.WriteFile(p, raw, 0o600)) //nolint:gosec // test path
				return p
			},
			wantText: "sha256 mismatch",
		},
		"tampered pk": {
			mutate: func(t *testing.T, dir string) string {
				t.Helper()
				p := filepath.Join(dir, pkName)
				raw, err := os.ReadFile(p)
				require.NoError(t, err)
				raw[len(raw)-1] ^= 0xff
				require.NoError(t, os.WriteFile(p, raw, 0o600)) //nolint:gosec // test path
				return p
			},
			wantText: "sha256 mismatch",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := makeAssets(t)
			offending := tc.mutate(t, dir)
			cfg, cfgPath := makeConfig(t, dir)

			_, err := pipelineQueues(cfg, cfgPath)
			require.ErrorContains(t, err, offending)
			if tc.wantText != "" {
				require.ErrorContains(t, err, tc.wantText)
			}

			p, ok := pipelineFor(cfg, backend.ProofTypeRollupAggregation)
			require.True(t, ok)
			_, _, err = buildRunner(cfg.Version, backend.ProofTypeRollupAggregation, p)
			require.ErrorContains(t, err, offending)
			if tc.wantText != "" {
				require.ErrorContains(t, err, tc.wantText)
			}
		})
	}
}
