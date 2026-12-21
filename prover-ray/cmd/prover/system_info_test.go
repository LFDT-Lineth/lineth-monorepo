package main

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/sysinfo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	flagMode        = "--mode"
	flagMachineInfo = "--machine-info"
)

func TestRunSystemInfo_ModesAndFlags(t *testing.T) {
	fullMode := string(backend.ProverModeFull)
	devPartialMode := string(backend.ProverModeDevPartial)

	t.Run("default mode is full", func(t *testing.T) {
		var out bytes.Buffer
		require.NoError(t, runSystemInfo(nil, &out))
		want, err := sysinfo.SystemInfo(fullMode)
		require.NoError(t, err)
		assert.Equal(t, string(want), out.String())
	})

	t.Run("dev-partial mode", func(t *testing.T) {
		var out bytes.Buffer
		require.NoError(t, runSystemInfo([]string{flagMode, devPartialMode}, &out))
		var doc map[string]any
		require.NoError(t, json.Unmarshal(out.Bytes(), &doc))
		assert.Equal(t, sysinfo.SystemInfoSchema, doc["schema"])
		assert.Equal(t, devPartialMode, doc["mode"])
	})

	t.Run("rejects test and dev modes", func(t *testing.T) {
		modes := []string{"test", string(backend.ProverModeDevMock), string(backend.ProverModeDevZkVM), "bogus"}
		for _, mode := range modes {
			var out bytes.Buffer
			err := runSystemInfo([]string{flagMode, mode}, &out)
			require.Error(t, err, "mode %q must be rejected", mode)
			assert.Empty(t, out.String())
		}
	})

	t.Run("machine-info has no system fields", func(t *testing.T) {
		var out bytes.Buffer
		require.NoError(t, runSystemInfo([]string{flagMachineInfo}, &out))
		var doc map[string]any
		require.NoError(t, json.Unmarshal(out.Bytes(), &doc))
		assert.Equal(t, sysinfo.MachineInfoSchema, doc["schema"])
		for _, forbidden := range []string{"provingSystem", "commit", "mode", "dependencies", "profile"} {
			assert.NotContains(t, doc, forbidden)
		}
	})

	t.Run("machine-info cannot be combined with mode", func(t *testing.T) {
		for _, args := range [][]string{
			{flagMachineInfo, flagMode, fullMode},
			{flagMachineInfo, flagMode, devPartialMode},
			{flagMode, fullMode, flagMachineInfo},
		} {
			var out bytes.Buffer
			err := runSystemInfo(args, &out)
			require.ErrorContains(t, err, "cannot be combined with --mode")
			assert.Empty(t, out.String())
		}
	})

	t.Run("rejects positional arguments", func(t *testing.T) {
		var out bytes.Buffer
		err := runSystemInfo([]string{"extra"}, &out)
		require.ErrorContains(t, err, "unexpected arguments")
		assert.Empty(t, out.String())
	})
}

func TestRun_DispatchesSystemInfo(t *testing.T) {
	err := run([]string{"system-info", flagMachineInfo, flagMode, string(backend.ProverModeFull)})
	require.ErrorContains(t, err, "cannot be combined with --mode",
		"run must route system-info to its own command, not the adapter")
}

// TestBinaryBuild_StampedAndUnstamped verifies:
//   - A release-stamped build prints the stamped version and commit in
//     `prover system-info` byte-identically across runs and records tracked
//     dependencies in `go version -m`.
//   - A plain `go build` without -ldflags reports Go's `(devel)` version and
//     embeds the git `vcs.revision` commit.
func TestBinaryBuild_StampedAndUnstamped(t *testing.T) {
	_, err := exec.LookPath("go")
	require.NoError(t, err, "go toolchain required")

	tmp := t.TempDir()
	const (
		stampedVer    = "releases/prover-ray/v1.8.1"
		stampedCommit = "0123456789abcdef0123456789abcdef01234567"
	)

	// Build stamped binary.
	stampedBin := filepath.Join(tmp, "prover-stamped")
	ldflags := "-X main.version=" + stampedVer + " -X main.commit=" + stampedCommit
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags", ldflags, "-o", stampedBin, ".") //nolint:gosec // test build
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "building stamped binary failed: %s", string(out))

	// `go version -m` records the module and tracked dependencies (Go omits
	// -ldflags from BuildInfo when -trimpath is set).
	verOut, err := exec.Command("go", "version", "-m", stampedBin).CombinedOutput() //nolint:gosec // test binary
	require.NoError(t, err, "go version -m failed: %s", string(verOut))
	assert.Contains(t, string(verOut), "github.com/LFDT-Lineth/zkc")
	assert.Contains(t, string(verOut), "-trimpath=true")

	// `system-info` reports stamped version/commit and is byte-identical across runs.
	si1, err := exec.Command(stampedBin, "system-info").Output() //nolint:gosec // test binary
	require.NoError(t, err)
	si2, err := exec.Command(stampedBin, "system-info", flagMode, string(backend.ProverModeFull)).Output() //nolint:gosec // test binary
	require.NoError(t, err)
	assert.Equal(t, si1, si2, "system-info must be byte-identical across runs")

	var doc map[string]any
	require.NoError(t, json.Unmarshal(si1, &doc))
	assert.Equal(t, sysinfo.SystemInfoSchema, doc["schema"])
	assert.Equal(t, stampedVer, doc["provingSystem"])
	assert.Equal(t, stampedCommit, doc["commit"])
	assert.Equal(t, string(backend.ProverModeFull), doc["mode"])

	// Build plain unstamped binary (no -ldflags).
	plainBin := filepath.Join(tmp, "prover-plain")
	cmd = exec.Command("go", "build", "-trimpath", "-o", plainBin, ".") //nolint:gosec // test build
	out, err = cmd.CombinedOutput()
	require.NoError(t, err, "building plain binary failed: %s", string(out))

	plainSI, err := exec.Command(plainBin, "system-info").Output() //nolint:gosec // test binary
	require.NoError(t, err)
	var plainDoc map[string]any
	require.NoError(t, json.Unmarshal(plainSI, &plainDoc))
	plainVer, _ := plainDoc["provingSystem"].(string)
	assert.Equal(t, "(devel)", plainVer, "plain go build should report Go's (devel) version")
	plainCommit, _ := plainDoc["commit"].(string)
	assert.Regexp(t, `^[0-9a-f]{40}$`, plainCommit, "plain go build in a git checkout should embed vcs.revision")
}
