package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/guests"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/jobadapter"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/jobadapter/subprocess"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/config"
	minimal_elf "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/minimal-elf"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fixtureDir = "../../backend/jobadapter/testdata"

const (
	cmdProve   = "prove"
	flagConfig = "--config"
	flagIn     = "--in"
	flagOut    = "--out"
)

// TestIntegration_AdapterSpawnsWorker builds the binary and runs the adapter,
// which spawns a "prover prove" worker per request and writes the response.
func TestIntegration_AdapterSpawnsWorker(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary and spawns worker processes")
	}
	dir := t.TempDir()
	bin := buildProver(t)

	queue := filepath.Join(dir, "queue")
	require.NoError(t, os.MkdirAll(filepath.Join(queue, "requests"), 0o750))
	cfg := filepath.Join(dir, "config.toml")
	require.NoError(t, os.WriteFile(cfg, []byte(
		"version = \"t\"\n[execution]\nprover_mode = \"dev-mock\"\nrequests_root_dir = \""+queue+"\"\n"), 0o600))

	name := "10-11-getZkL2ExecutionProofV1.json"
	reqData, err := os.ReadFile(filepath.Join(fixtureDir, "request_single_block.json"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(queue, "requests", name), reqData, 0o600)) //nolint:gosec // G703: test-controlled path

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, flagConfig, cfg)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	require.NoError(t, cmd.Start())
	defer func() { _ = cmd.Process.Kill() }()

	respPath := filepath.Join(queue, "responses", name)
	require.Eventually(t, func() bool {
		_, statErr := os.Stat(respPath)
		return statErr == nil
	}, 30*time.Second, 200*time.Millisecond, "adapter must spawn a worker and produce a response")

	resp := readJSON(t, respPath)
	assert.Equal(t, "t-dev-mock", resp["proverVersion"])
	assert.FileExists(t, filepath.Join(queue, "requests-done", name+".success"))
}

func TestRun_RequiresConfig(t *testing.T) {
	t.Setenv("CONFIG_FILE", "")
	err := run([]string{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "config")
}

func TestRun_RejectsInvalidMode(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(cfg, []byte(
		"version = \"t\"\n[execution]\nprover_mode = \"bogus\"\nrequests_root_dir = \"/tmp\"\n"), 0o600))
	//nolint:goconst
	err := run([]string{flagConfig, cfg})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid prover_mode")
}

func devMockConfig(t *testing.T, dir string) string {
	t.Helper()
	cfg := filepath.Join(dir, "config.toml")
	require.NoError(t, os.WriteFile(cfg, []byte(
		"version = \"t\"\n[execution]\nprover_mode = \"dev-mock\"\nrequests_root_dir = \""+dir+"\"\n"), 0o600))
	return cfg
}

// TestRunProve_DevMock runs the one-shot worker: read a request file, prove it,
// write the response file.
func TestRunProve_DevMock(t *testing.T) {
	dir := t.TempDir()
	cfg := devMockConfig(t, dir)

	reqData, err := os.ReadFile(filepath.Join(fixtureDir, "request_single_block.json"))
	require.NoError(t, err)
	inPath := filepath.Join(dir, "request.json")
	require.NoError(t, os.WriteFile(inPath, reqData, 0o600)) //nolint:gosec // G703: test-controlled path
	outPath := filepath.Join(dir, "response.json")

	require.NoError(t, run([]string{
		cmdProve, flagConfig, cfg, flagIn, inPath, flagOut, outPath,
	}))

	resp := readJSON(t, outPath)
	assert.Equal(t, "t-dev-mock", resp["proverVersion"])
	assert.Equal(t, "0x", resp["guestOutput"], "dev-mock runs no guest")
	assert.NotContains(t, resp, "publicInputs")
}

// TestRunProve_RemovesGoGenBinaries checks that a prove run with gogen leaves
// no gogen binaries behind, also when the job fails.
func TestRunProve_RemovesGoGenBinaries(t *testing.T) {
	_, err := exec.LookPath("go")
	require.NoError(t, err, "the Go toolchain should be on PATH to run gogen")
	dir, tmp := t.TempDir(), t.TempDir()
	guestsDir := filepath.Join(dir, "guests")
	require.NoError(t, os.Mkdir(guestsDir, 0o700))
	id := guests.ProgramID(minimal_elf.MinimalElfProgram)
	elfPath := filepath.Join(guestsDir, fmt.Sprintf("test-v0.0.0-%x.elf", id[:]))
	require.NoError(t, os.WriteFile(elfPath, minimal_elf.MinimalElfProgram, 0o600)) //nolint:gosec // G703: test-controlled path
	cfg := filepath.Join(dir, "config.toml")
	require.NoError(t, os.WriteFile(cfg, []byte("version = \"t\"\ngogen = true\nguests_dir = \""+guestsDir+
		"\"\n[execution]\nprover_mode = \"dev-zkvm\"\nrequests_root_dir = \""+dir+"\"\n"), 0o600))

	var req map[string]any
	reqData, err := os.ReadFile(filepath.Join(fixtureDir, "request_single_block.json"))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(reqData, &req))
	req["guestProgramId"] = fmt.Sprintf("0x%x", id[:])
	reqData, err = json.Marshal(req)
	require.NoError(t, err)
	inPath := filepath.Join(dir, "request.json")
	require.NoError(t, os.WriteFile(inPath, reqData, 0o600)) //nolint:gosec // G703: test-controlled path

	// The minimal guest writes no l2-execution output, so the job fails after
	// the gogen binary is built.
	t.Setenv("TMPDIR", tmp)
	err = run([]string{cmdProve, flagConfig, cfg, flagIn, inPath, flagOut, filepath.Join(dir, "response.json")})
	require.Error(t, err)

	left, err := filepath.Glob(filepath.Join(tmp, "zkcgen*"))
	require.NoError(t, err)
	assert.Empty(t, left, "the prove run should remove its gogen binaries")
}

func TestRunProve_RequiresInOut(t *testing.T) {
	cfg := devMockConfig(t, t.TempDir())
	err := run([]string{cmdProve, flagConfig, cfg})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--in and --out")
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(data, &out))
	return out
}

func buildProver(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "prover")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

// proveOnlyConfig has no queue folder, which a "prover prove" child does not need.
func proveOnlyConfig(t *testing.T) string {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(cfg, []byte(
		"version = \"t\"\n[execution]\nprover_mode = \"dev-mock\"\n"), 0o600))
	return cfg
}

func TestIntegration_ProveStdinStdout(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	bin := buildProver(t)
	reqData, err := os.ReadFile(filepath.Join(fixtureDir, "request_single_block.json"))
	require.NoError(t, err)

	cmd := exec.Command(bin, cmdProve, flagConfig, proveOnlyConfig(t),
		"--type", "l2-execution", "--id", "job-1", flagIn, "-", flagOut, "-")
	cmd.Stdin = bytes.NewReader(reqData)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = os.Stderr
	require.NoError(t, cmd.Run())

	var resp map[string]any
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &resp), "stdout must be the response JSON only")
	assert.Equal(t, "t-dev-mock", resp["proverVersion"])
}

// reserveStdoutChildEnv makes TestReserveStdout_EarlyWriter run as the child.
const reserveStdoutChildEnv = "PROVER_TEST_RESERVE_STDOUT_CHILD"

// TestReserveStdout_EarlyWriter runs itself as a child process. The child
// writes through a writer taken from os.Stdout before the reservation, like a
// logger created at package initialization.
func TestReserveStdout_EarlyWriter(t *testing.T) {
	if os.Getenv(reserveStdoutChildEnv) == "1" {
		early := os.Stdout
		out, _, err := reserveStdout()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Fprint(early, "log line")
		fmt.Fprint(out, "response")
		os.Exit(0)
	}

	cmd := exec.Command(os.Args[0], //nolint:gosec // G204: re-executes this test binary
		"-test.run=^TestReserveStdout_EarlyWriter$")
	cmd.Env = append(os.Environ(), reserveStdoutChildEnv+"=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	require.NoError(t, cmd.Run(), "stderr: %s", stderr.String())
	assert.Equal(t, "response", stdout.String())
	assert.Contains(t, stderr.String(), "log line")
}

func TestIntegration_SubprocessCommand_DevMock(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary and spawns child processes")
	}
	cmd := subprocess.Command{Bin: buildProver(t), ConfigPath: proveOnlyConfig(t)}
	reqData, err := os.ReadFile(filepath.Join(fixtureDir, "request_single_block.json"))
	require.NoError(t, err)

	t.Run("success", func(t *testing.T) {
		res := cmd.Run(context.Background(),
			jobadapter.RunRequest{ID: "job-ok", Type: backend.ProofTypeL2Execution, Body: reqData})
		require.Equal(t, jobadapter.RunStatusSuccess, res.Status, "err: %v", res.Err)
		raw, ok := res.ResponseBody.(json.RawMessage)
		require.True(t, ok)
		var resp map[string]any
		require.NoError(t, json.Unmarshal(raw, &resp))
		assert.Equal(t, "t-dev-mock", resp["proverVersion"])
	})

	t.Run("invalid request", func(t *testing.T) {
		res := cmd.Run(context.Background(),
			jobadapter.RunRequest{ID: "job-bad", Type: backend.ProofTypeL2Execution, Body: []byte(`{}`)})
		assert.Equal(t, jobadapter.RunStatusFailed, res.Status)
		assert.Equal(t, jobadapter.FailureCodeInvalidInput, res.FailureCode,
			"the child's own failure code must reach the parent")
	})
}

func TestRunProve_StdinRequiresType(t *testing.T) {
	err := run([]string{cmdProve, flagConfig, proveOnlyConfig(t), flagIn, "-", flagOut, "-"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--type is required")
}

func TestRunProve_NoQueueFolder(t *testing.T) {
	dir := t.TempDir()
	reqData, err := os.ReadFile(filepath.Join(fixtureDir, "request_single_block.json"))
	require.NoError(t, err)
	inPath := filepath.Join(dir, "10-10-getZkL2ExecutionProofV1.json")
	require.NoError(t, os.WriteFile(inPath, reqData, 0o600)) //nolint:gosec // G703: test-controlled path
	outPath := filepath.Join(dir, "response.json")

	require.NoError(t, run([]string{cmdProve, flagConfig, proveOnlyConfig(t), flagIn, inPath, flagOut, outPath}))
	assert.Equal(t, "t-dev-mock", readJSON(t, outPath)["proverVersion"])
}

func TestRun_AdapterRequiresQueueFolder(t *testing.T) {
	err := run([]string{flagConfig, proveOnlyConfig(t)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "requests_root_dir")
}

func TestRequestIdentity(t *testing.T) {
	tests := map[string]struct {
		in, typ, id string
		wantType    backend.ProofType
		wantID      string
		wantErr     string
	}{
		"from file name": {
			in: "/q/10-11-getZkRollupProofV1.json", wantType: backend.ProofTypeRollup, wantID: "10-11-getZkRollupProofV1",
		},
		"flags win over file name": {
			in: "/q/10-11-getZkRollupProofV1.json", typ: "rollup-aggregation", id: "x",
			wantType: backend.ProofTypeRollupAggregation, wantID: "x",
		},
		"stdin with type":    {in: "-", typ: "l2-execution", wantType: backend.ProofTypeL2Execution, wantID: "stdin"},
		"stdin without type": {in: "-", wantErr: "--type is required"},
		"unknown type":       {in: "-", typ: "blob", wantErr: "invalid --type"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			gotType, gotID, err := requestIdentity(tc.in, tc.typ, tc.id)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantType, gotType)
			assert.Equal(t, tc.wantID, gotID)
		})
	}
}

// The golden vector of riscv-guests/build_common/program_id.zig.
const (
	goldenELF = "\x7fELFguest data"
	goldenID  = "0x8e7dae55483e7b63d384e441238245d76cf07ab4dd89eaac76e00ce9e811a665"
)

func TestRunProgramID(t *testing.T) {
	elf := filepath.Join(t.TempDir(), "guest.elf")
	require.NoError(t, os.WriteFile(elf, []byte(goldenELF), 0o600))

	var out bytes.Buffer
	require.NoError(t, runProgramID([]string{"--elf", elf}, &out))
	assert.Equal(t, goldenID+"\n", out.String(), "the Program ID is the 0x-prefixed keccak256 of the ELF bytes")
}

func TestRunProgramID_Errors(t *testing.T) {
	tests := map[string]struct {
		args    []string
		wantErr string
	}{
		"no elf":       {args: nil, wantErr: "--elf is required"},
		"missing file": {args: []string{"--elf", filepath.Join(t.TempDir(), "missing.elf")}, wantErr: "reading guest ELF"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var out bytes.Buffer
			err := runProgramID(tc.args, &out)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
			assert.Empty(t, out.String(), "nothing is printed on error")
		})
	}
}

func TestRun_DispatchesProgramID(t *testing.T) {
	err := run([]string{"program-id"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--elf is required", "run must route program-id to its own command, not the adapter")
}

func TestPipelineFor_GuestsDir(t *testing.T) {
	cfg := &config.Config{
		GuestsDir:   "/data/guests",
		Execution:   config.Execution{ProverMode: "dev-zkvm"},
		Rollup:      config.Pipeline{ProverMode: "dev-mock"},
		Aggregation: config.Pipeline{ProverMode: "dev-mock"},
	}
	for _, typ := range proofTypes {
		p, ok := pipelineFor(cfg, typ)
		require.True(t, ok, "%s is configured", typ)
		assert.Equal(t, "/data/guests", p.guestsDir, "%s must find its guest in the shared guests folder", typ)
	}
}

// TestPipelineFor_Shards checks that the top-level shard settings reach every pipeline.
func TestPipelineFor_Shards(t *testing.T) {
	cfg := &config.Config{
		ShardSize:    500000,
		ShardWorkers: 10,
		Execution:    config.Execution{ProverMode: string(backend.ProverModeDevPartial)},
		Rollup:       config.Pipeline{ProverMode: string(backend.ProverModeDevMock)},
		Aggregation:  config.Pipeline{ProverMode: string(backend.ProverModeDevMock)},
	}
	for _, typ := range proofTypes {
		p, ok := pipelineFor(cfg, typ)
		require.True(t, ok, "%s should be configured", typ)
		assert.Equal(t, uint64(500000), p.shardSize, "%s should use the top-level shard_size", typ)
		assert.Equal(t, 10, p.shardWorkers, "%s should use the top-level shard_workers", typ)
	}
}

func TestRunProve_DevZkVMRequiresGuestsDir(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.toml")
	require.NoError(t, os.WriteFile(cfg, []byte("version = \"t\"\n[execution]\nprover_mode = \"dev-zkvm\"\n"), 0o600))
	in := filepath.Join(dir, "1-1-getZkL2ExecutionProofV1.json")
	reqData, err := os.ReadFile(filepath.Join(fixtureDir, "request_single_block.json"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(in, reqData, 0o600)) //nolint:gosec // G703: test-controlled path

	err = run([]string{cmdProve, flagConfig, cfg, flagIn, in, flagOut, filepath.Join(dir, "out.json")})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "guests folder", "dev-zkvm without guests_dir must fail with a clear error")
}
