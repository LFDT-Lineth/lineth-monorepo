// Command prover runs either the queue adapter or a one-shot prover:
//
//	prover --config <toml>                                 watch the queues, prove each request
//	prover prove --config <toml> --in <req> --out <resp>   prove one request, exit with a code
//	prover program-id --elf <guest ELF>                    print the guest Program ID
//	prover system-info [--mode full|dev-partial | --machine-info]
//	prover generate-verifier-assets --target zig|gnark [--mode full|dev-partial] --output <dir> [gnark flags]
//
// Config is a TOML file (--config or CONFIG_FILE). The queue adapter runs each
// request in a "prover prove" child. --in and --out also accept "-" for stdin
// and stdout.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/assets"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/guests"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/jobadapter"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/jobadapter/filesystem"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/jobadapter/subprocess"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/sysinfo"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/config"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets"
	gnarklogger "github.com/consensys/gnark/logger"
	"github.com/sirupsen/logrus"
	"golang.org/x/sys/unix"
)

// version and commit are stamped by the release build via:
//
//	-ldflags "-X main.version=releases/prover-ray/vX.Y.Z -X main.commit=<40-hex>"
//
// When empty (plain `go build`), [sysinfo.CurrentBuildInfo] falls back to Go's
// embedded build info.
var (
	version string
	commit  string
)

func init() {
	gnarklogger.SetOutput(os.Stderr)
	sysinfo.SetBuildInfo(version, commit)
}

// exitCodeFor maps a command error to the CLI exit code: 0 on success, 2 when
// the requested operation is not implemented in this build, 1 otherwise.
func exitCodeFor(err error) int {
	if err == nil {
		return 0
	}
	if errors.Is(err, backend.ErrNotImplemented) {
		return 2
	}
	return 1
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		logrus.Errorf("prover: %v", err)
		os.Exit(exitCodeFor(err))
	}
}

func run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "prove":
			return runProve(args[1:])
		case "program-id":
			return runProgramID(args[1:], os.Stdout)
		case "system-info":
			return runSystemInfo(args[1:], os.Stdout)
		case "generate-verifier-assets":
			return runGenerateVerifierAssets(args[1:])
		}
	}
	return runAdapter(args)
}

// loadConfig loads the config (--config or CONFIG_FILE) and sets the log level.
// It returns the resolved path, which the adapter passes to the provers it spawns.
func loadConfig(configPath string) (*config.Config, string, error) {
	path := configPath
	if path == "" {
		path = os.Getenv("CONFIG_FILE")
	}
	if path == "" {
		return nil, "", fmt.Errorf("--config (or CONFIG_FILE) is required")
	}
	cfg, err := config.NewConfigFromFile(path)
	if err != nil {
		return nil, "", err
	}
	if cfg.LogLevel >= int(logrus.PanicLevel) && cfg.LogLevel <= int(logrus.TraceLevel) {
		logrus.SetLevel(logrus.Level(cfg.LogLevel))
	}
	return cfg, path, nil
}

// pipeline is one proof type's resolved config. priority is the queue tiebreaker
// (execution 0, rollup 1, aggregation 2).
type pipeline struct {
	mode            backend.ProverMode
	requestsRootDir string
	shardWorkers    int
	gogen           bool
	guestsDir       string
	assetsDir       string
	priority        int
}

func usesGnarkAssets(t backend.ProofType, p pipeline) bool {
	return t == backend.ProofTypeRollupAggregation &&
		p.assetsDir != "" &&
		(p.mode == backend.ProverModeFull || p.mode == backend.ProverModeDevPartial)
}

// proofTypes lists the proof types in priority order (lower priority value first).
var proofTypes = []backend.ProofType{
	backend.ProofTypeL2Execution,
	backend.ProofTypeRollup,
	backend.ProofTypeRollupAggregation,
}

// pipelineFor resolves the config for a proof type. ok is false when the pipeline
// is not configured (rollup and aggregation are optional).
func pipelineFor(cfg *config.Config, t backend.ProofType) (p pipeline, ok bool) {
	switch t {
	case backend.ProofTypeL2Execution:
		return pipeline{
			mode:            backend.ProverMode(cfg.Execution.ProverMode),
			requestsRootDir: cfg.Execution.RequestsRootDir,
			shardWorkers:    cfg.ShardWorkers,
			gogen:           cfg.GoGen,
			guestsDir:       cfg.GuestsDir,
			assetsDir:       cfg.AssetsDir,
			priority:        0,
		}, true
	case backend.ProofTypeRollup:
		if !cfg.Rollup.Configured() {
			return pipeline{}, false
		}
		return pipeline{
			mode:            backend.ProverMode(cfg.Rollup.ProverMode),
			requestsRootDir: cfg.Rollup.RequestsRootDir,
			shardWorkers:    cfg.ShardWorkers,
			gogen:           cfg.GoGen,
			guestsDir:       cfg.GuestsDir,
			assetsDir:       cfg.AssetsDir,
			priority:        1,
		}, true
	case backend.ProofTypeRollupAggregation:
		if !cfg.Aggregation.Configured() {
			return pipeline{}, false
		}
		return pipeline{
			mode:            backend.ProverMode(cfg.Aggregation.ProverMode),
			requestsRootDir: cfg.Aggregation.RequestsRootDir,
			shardWorkers:    cfg.ShardWorkers,
			gogen:           cfg.GoGen,
			guestsDir:       cfg.GuestsDir,
			assetsDir:       cfg.AssetsDir,
			priority:        2,
		}, true
	}
	return pipeline{}, false
}

// buildRunner builds the request-to-response runner for one pipeline, backed by an
// in-process Core, and returns that Core for the caller to close.
func buildRunner(version string, t backend.ProofType, p pipeline) (*jobadapter.Runner, *backend.Core, error) {
	var gnarkAssets *backend.GnarkAssets
	if usesGnarkAssets(t, p) {
		loaded, err := assets.LoadGnarkDir(p.assetsDir, string(p.mode))
		if err != nil {
			return nil, nil, fmt.Errorf("loading gnark assets: %w", err)
		}
		gnarkAssets = &backend.GnarkAssets{CCS: loaded.CCS, PK: loaded.PK}
	}
	core, err := backend.New(backend.Config{
		Mode:         p.mode,
		GuestsDir:    p.guestsDir,
		ShardWorkers: p.shardWorkers,
		GoGen:        p.gogen,
		GnarkAssets:  gnarkAssets,
	})

	if err != nil {
		return nil, nil, fmt.Errorf("building prover core: %w", err)
	}
	runner, err := jobadapter.NewRunner(core, version, jobadapter.WithMode(p.mode))
	return runner, core, err
}

// runAdapter watches one queue per configured pipeline and spawns a "prover
// prove" child for each request.
func runAdapter(args []string) error {
	fs := flag.NewFlagSet("prover", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to the TOML config file (or set CONFIG_FILE)")
	localID := fs.String("local-id", "", "worker id for job claiming and crash recovery (or set WORKER_ID)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, path, err := loadConfig(*configPath)
	if err != nil {
		return err
	}
	if err := cfg.ValidateQueues(); err != nil {
		return fmt.Errorf("invalid config %q: %w", path, err)
	}

	queues, err := pipelineQueues(cfg, path)
	if err != nil {
		return err
	}

	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("finding prover binary: %w", err)
	}
	adapter, err := filesystem.New(
		filesystem.Config{Queues: queues, WorkerID: resolveWorkerID(*localID)},
		spawnProver(subprocess.Command{Bin: self, ConfigPath: path}))
	if err != nil {
		return fmt.Errorf("building filesystem adapter: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return adapter.Run(ctx)
}

// pipelineQueues checks every configured pipeline of the config read from path
// and returns their queues. It logs the warnings of the checks.
func pipelineQueues(cfg *config.Config, path string) ([]filesystem.Queue, error) {
	var queues []filesystem.Queue
	for _, t := range proofTypes {
		p, ok := pipelineFor(cfg, t)
		if !ok {
			continue
		}
		warnings, err := checkPipeline(t, p)
		if err != nil {
			return nil, fmt.Errorf("invalid config %q: %w", path, err)
		}
		for _, w := range warnings {
			logrus.Warn(w)
		}
		if usesGnarkAssets(t, p) {
			if _, err := assets.VerifyGnarkDir(p.assetsDir, string(p.mode)); err != nil {
				return nil, fmt.Errorf("invalid config %q: %w", path, err)
			}
		}
		queues = append(queues, filesystem.Queue{RequestsRootDir: p.requestsRootDir, Priority: p.priority})
		if p.mode.IsDev() {
			logrus.Warnf("prover-ray %s in DEV mode %q against %s: responses are NOT real proofs",
				t, p.mode, p.requestsRootDir)
		}
	}
	return queues, nil
}

// resolveWorkerID picks the worker id from the flag, then WORKER_ID, then the
// hostname. A stable id lets a restarted worker requeue its own crashed jobs.
func resolveWorkerID(flagID string) string {
	if flagID != "" {
		return flagID
	}
	if env := os.Getenv("WORKER_ID"); env != "" {
		return env
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		return h
	}
	return "prover-ray"
}

// spawnProver returns the adapter's RunProver. The proof type and job id come
// from the request file name.
func spawnProver(cmd subprocess.Command) filesystem.RunProver {
	return func(ctx context.Context, name string, request []byte) ([]byte, int, error) {
		out, err := cmd.Spawn(ctx, jobadapter.RunRequest{
			ID:   strings.TrimSuffix(name, filepath.Ext(name)),
			Type: jobadapter.ProofTypeForName(name),
			Body: request,
		})
		if err != nil {
			return nil, 0, err
		}
		return out.Response, out.ExitCode, nil
	}
}

// stdStream is the --in / --out value for stdin / stdout.
const stdStream = "-"

// validProofTypes are the values accepted by --type.
var validProofTypes = map[backend.ProofType]bool{
	backend.ProofTypeL2Execution:       true,
	backend.ProofTypeRollup:            true,
	backend.ProofTypeRollupAggregation: true,
}

// runProve proves one request, writes the response, and exits with a code.
func runProve(args []string) error {
	fs := flag.NewFlagSet("prover prove", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to the TOML config file (or set CONFIG_FILE)")
	inPath := fs.String("in", "", `request file to prove, or "-" for stdin (required)`)
	outPath := fs.String("out", "", `file to write the response to, or "-" for stdout (required)`)
	typeFlag := fs.String("type", "", `proof type (l2-execution, rollup, rollup-aggregation); `+
		`required with --in -, otherwise read from the request file name`)
	idFlag := fs.String("id", "", "job id used in logs and failure bodies; defaults to the request file name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *inPath == "" || *outPath == "" {
		return fmt.Errorf("--in and --out are required")
	}

	// Reserve stdout for the response: the ZkC DEBUG instruction writes to
	// os.Stdout.
	respOut := os.Stdout
	if *outPath == stdStream {
		out, restore, err := reserveStdout()
		if err != nil {
			return err
		}
		defer restore()
		respOut = out
	}

	cfg, path, err := loadConfig(*configPath)
	if err != nil {
		return err
	}
	proofType, id, err := requestIdentity(*inPath, *typeFlag, *idFlag)
	if err != nil {
		return err
	}
	p, ok := pipelineFor(cfg, proofType)
	if !ok {
		return fmt.Errorf("proof type %q is not configured", proofType)
	}
	// The adapter logs the warnings at startup. They are not logged here, as
	// this runs for every job.
	if _, err := checkPipeline(proofType, p); err != nil {
		return fmt.Errorf("invalid config %q: %w", path, err)
	}
	runner, core, err := buildRunner(cfg.Version, proofType, p)
	if err != nil {
		return err
	}
	defer func() {
		if err := core.Close(); err != nil {
			logrus.Warnf("removing the gogen binaries: %v", err)
		}
	}()

	body, err := readRequest(*inPath)
	if err != nil {
		return err
	}

	result := runner.Run(context.Background(),
		jobadapter.RunRequest{ID: id, Type: proofType, Body: body})

	data, err := json.MarshalIndent(result.ResponseBody, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding response: %w", err)
	}
	if err := writeResponse(*outPath, respOut, data); err != nil {
		return err
	}

	// Response is always written; the exit code signals success or failure.
	if result.Status != jobadapter.RunStatusSuccess {
		if result.Err != nil {
			return fmt.Errorf("prove failed: %w", result.Err)
		}
		return fmt.Errorf("prove failed with status %s", result.Status)
	}
	return nil
}

// requestIdentity returns the proof type and job id from the flags, or from the
// request file name.
func requestIdentity(inPath, typeFlag, idFlag string) (backend.ProofType, string, error) {
	var proofType backend.ProofType
	switch {
	case typeFlag != "":
		proofType = backend.ProofType(typeFlag)
		if !validProofTypes[proofType] {
			return "", "", fmt.Errorf("invalid --type %q", typeFlag)
		}
	case inPath == stdStream:
		return "", "", fmt.Errorf("--type is required when the request is read from stdin")
	default:
		proofType = jobadapter.ProofTypeForName(filepath.Base(inPath))
	}

	id := idFlag
	if id == "" && inPath != stdStream {
		name := filepath.Base(inPath)
		id = strings.TrimSuffix(name, filepath.Ext(name))
	}
	if id == "" {
		id = "stdin"
	}
	return proofType, id, nil
}

func readRequest(inPath string) ([]byte, error) {
	if inPath == stdStream {
		body, err := io.ReadAll(os.Stdin)
		if err != nil {
			return nil, fmt.Errorf("reading request from stdin: %w", err)
		}
		return body, nil
	}
	body, err := os.ReadFile(inPath)
	if err != nil {
		return nil, fmt.Errorf("reading request file: %w", err)
	}
	return body, nil
}

// reserveStdout returns a copy of the stdout file descriptor and points file
// descriptor 1 at stderr. All other output to stdout then goes to stderr,
// including writers that took os.Stdout at package initialization. restore
// points file descriptor 1 back at the original stdout.
func reserveStdout() (out *os.File, restore func(), err error) {
	fd, err := unix.Dup(unix.Stdout)
	if err != nil {
		return nil, nil, fmt.Errorf("reserving stdout: %w", err)
	}
	out = os.NewFile(uintptr(fd), "stdout")
	if err := unix.Dup2(unix.Stderr, unix.Stdout); err != nil {
		_ = out.Close()
		return nil, nil, fmt.Errorf("redirecting stdout to stderr: %w", err)
	}
	restore = func() {
		_ = unix.Dup2(fd, unix.Stdout)
		_ = out.Close()
	}
	return out, restore, nil
}

func writeResponse(outPath string, stdout io.Writer, data []byte) error {
	if outPath == stdStream {
		if _, err := stdout.Write(data); err != nil {
			return fmt.Errorf("writing response to stdout: %w", err)
		}
		return nil
	}
	if err := os.WriteFile(outPath, data, 0o600); err != nil {
		return fmt.Errorf("writing response file: %w", err)
	}
	return nil
}

// runProgramID prints the guest Program ID of an ELF: the 0x-prefixed keccak256
// of its bytes.
func runProgramID(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("prover program-id", flag.ContinueOnError)
	elfPath := fs.String("elf", "", "guest ELF to compute the Program ID of (required)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *elfPath == "" {
		return fmt.Errorf("--elf is required")
	}
	elf, err := os.ReadFile(*elfPath)
	if err != nil {
		return fmt.Errorf("reading guest ELF: %w", err)
	}
	id := guests.ProgramID(elf)
	_, err = fmt.Fprintf(out, "0x%x\n", id[:])
	return err
}

// runSystemInfo prints either the proving system JSON (lineth.prover.system/v1)
// for --mode, or host machine info (lineth.prover.machine/v1) for --machine-info.
// It reads no config file.
func runSystemInfo(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("prover system-info", flag.ContinueOnError)
	mode := fs.String("mode", string(backend.ProverModeFull), "prover mode: full or dev-partial")
	machineInfo := fs.Bool("machine-info", false, "print host machine info instead of proving system info")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	modeSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "mode" {
			modeSet = true
		}
	})
	if *machineInfo {
		if modeSet {
			return fmt.Errorf("--machine-info cannot be combined with --mode")
		}
		data, err := sysinfo.MachineInfo(context.Background())
		if err != nil {
			return err
		}
		_, err = out.Write(data)
		return err
	}
	data, err := sysinfo.SystemInfo(*mode)
	if err != nil {
		return err
	}
	_, err = out.Write(data)
	return err
}

// runGenerateVerifierAssets emits the verifier assets and canonical asset
// manifest for --target and --mode into --output. It reads no config file.
func runGenerateVerifierAssets(args []string) error {
	fs := flag.NewFlagSet("prover generate-verifier-assets", flag.ContinueOnError)
	targetStr := fs.String("target", "", "verifier target: zig or gnark (required)")
	mode := fs.String("mode", string(backend.ProverModeFull), "prover mode: full or dev-partial")
	outputDir := fs.String("output", "", "output directory for generated assets (required)")
	srsPath := fs.String("srs", "", "canonical KZG SRS dump file (for --target gnark --mode full)")
	srsSHA256 := fs.String("srs-sha256", "", "expected lowercase hex SHA-256 of --srs")
	srsLagrangePath := fs.String("srs-lagrange", "", "optional Lagrange KZG SRS dump file")
	srsLagrangeSHA256 := fs.String("srs-lagrange-sha256", "", "expected lowercase hex SHA-256 of --srs-lagrange")
	provingKeyPath := fs.String("proving-key", "", "existing PLONK proving key to derive .vk and _verifier.sol")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", fs.Args())
	}
	if *targetStr == "" {
		return fmt.Errorf("--target is required")
	}
	target, err := targets.Parse(*targetStr)
	if err != nil {
		return err
	}
	if *outputDir == "" {
		return fmt.Errorf("--output is required")
	}
	_, err = assets.Generate(*mode, target, *outputDir, assets.GenerateOptions{
		SRSPath:           *srsPath,
		SRSSHA256:         *srsSHA256,
		SRSLagrangePath:   *srsLagrangePath,
		SRSLagrangeSHA256: *srsLagrangeSHA256,
		ProvingKeyPath:    *provingKeyPath,
	})
	return err
}
