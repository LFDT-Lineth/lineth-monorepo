// Package config loads the prover-ray TOML configuration: viper reads the file
// and UnmarshalExact rejects any unknown key.
package config

import (
	"fmt"

	"github.com/spf13/viper"
)

// Config is the top-level prover-ray configuration: top-level metadata plus a
// section per proof pipeline. [execution] is required; [rollup] and
// [aggregation] are optional (watched only when configured).
type Config struct {
	// Version is echoed to the coordinator as proverVersion.
	Version string `mapstructure:"version"`
	// LogLevel is a logrus level (0=panic … 6=trace); 4 is info.
	LogLevel int `mapstructure:"log_level"`
	// Execution configures the L2-execution pipeline.
	Execution Execution `mapstructure:"execution"`
	// Rollup configures the rollup (compression) pipeline.
	Rollup Pipeline `mapstructure:"rollup"`
	// Aggregation configures the aggregation pipeline.
	Aggregation Pipeline `mapstructure:"aggregation"`
	// GuestsDir holds the guest ELFs, found by the guestProgramId of each
	// request. Required by every mode that runs a guest.
	GuestsDir string `mapstructure:"guests_dir"`
	// GoGen runs the guests of every pipeline with gogen instead of the
	// interpreter. On by default.
	GoGen bool `mapstructure:"gogen"`
	// ShardSize is the number of executed RISC-V instructions per trace shard;
	// zero is one shard. dev-partial needs it for a real block, whose single
	// shard does not fit in a column. full needs it. dev-mock and dev-zkvm
	// ignore it.
	ShardSize uint64 `mapstructure:"shard_size"`
	// AssetsDir holds the keys of the gnark wrapper of the conglomeration
	// root. Required by aggregation in full; the other pipelines and modes
	// ignore it.
	AssetsDir string `mapstructure:"assets_dir"`
	// ShardWorkers is the number of shards traced and proved at the same time;
	// zero or one is one at a time. Each shard in progress needs about 30 to
	// 35 GiB, on top of the trace checkpoints, measured on the blocks listed in
	// docs/prover-modes.md. It needs shard_size, and dev-mock and dev-zkvm
	// ignore it.
	ShardWorkers int `mapstructure:"shard_workers"`
}

// Execution holds the L2-execution pipeline settings.
type Execution struct {
	// ProverMode is one of backend.ProverMode (dev-mock, dev-zkvm, dev-partial, full).
	ProverMode string `mapstructure:"prover_mode"`
	// RequestsRootDir contains the requests/, responses/, requests-done/ queue.
	RequestsRootDir string `mapstructure:"requests_root_dir"`
	// NativeRunnerBin is the native l2_execution_runner binary, optional in
	// dev-zkvm and dev-partial, which then check the guest output against it.
	// It is a path or a name found on PATH, and must be a program that can
	// be run; the other modes ignore it.
	NativeRunnerBin string `mapstructure:"native_runner_bin"`
}

// Pipeline holds the rollup and aggregation pipeline settings. Their guests are
// found in guests_dir; the native runner is an execution setting.
type Pipeline struct {
	ProverMode      string `mapstructure:"prover_mode"`
	RequestsRootDir string `mapstructure:"requests_root_dir"`
}

// Configured reports whether the pipeline is set (either field is set).
func (p Pipeline) Configured() bool {
	return p.ProverMode != "" || p.RequestsRootDir != ""
}

// NewConfigFromFile reads and validates a TOML config. It uses viper with
// UnmarshalExact, so an unknown key is an error rather than being silently
// ignored.
func NewConfigFromFile(path string) (*Config, error) {
	v := viper.New()
	v.SetConfigFile(path)
	v.SetDefault("gogen", true)
	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("reading config %q: %w", path, err)
	}
	var cfg Config
	if err := v.UnmarshalExact(&cfg); err != nil {
		return nil, fmt.Errorf("parsing config %q: %w", path, err)
	}
	if err := cfg.validate(); err != nil {
		return nil, fmt.Errorf("invalid config %q: %w", path, err)
	}
	return &cfg, nil
}

func (c *Config) validate() error {
	if c.Version == "" {
		return fmt.Errorf("version must be set")
	}
	if c.Execution.ProverMode == "" {
		return fmt.Errorf("execution.prover_mode must be set")
	}
	if c.ShardWorkers < 0 {
		return fmt.Errorf("shard_workers must not be negative")
	}
	for name, p := range map[string]Pipeline{"rollup": c.Rollup, "aggregation": c.Aggregation} {
		if p.Configured() && p.ProverMode == "" {
			return fmt.Errorf("%s.prover_mode must be set when %s is configured", name, name)
		}
	}
	return nil
}

// ValidateQueues checks that every configured pipeline has a queue folder. Only
// the queue supervisor needs them.
func (c *Config) ValidateQueues() error {
	if c.Execution.RequestsRootDir == "" {
		return fmt.Errorf("execution.requests_root_dir must be set")
	}
	for name, p := range map[string]Pipeline{"rollup": c.Rollup, "aggregation": c.Aggregation} {
		if p.Configured() && p.RequestsRootDir == "" {
			return fmt.Errorf("%s.requests_root_dir must be set when %s is configured", name, name)
		}
	}
	return nil
}
