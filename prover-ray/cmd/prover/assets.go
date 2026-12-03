package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/conglomeration"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/conglomeration/gnarkwrap"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets/zig"
)

const assetsGeneratedBy = "prover generate-verifier-assets"

// runGenerateVerifierAssets writes to --output what the verifier of a target
// needs for the proofs of a mode:
//
//	zig    <mode>_zig.zig, the system verifier-ray is built with
//	gnark  the keys and the Solidity verifier of the wrapper circuit (full only)
//
// In full the assets are those of the prover's conglomeration tree (see
// conglomeration.Tree), which follows from the config (shard_size): they only
// match the proofs of a prover with the same config. In dev-partial the system
// is the devmode one.
func runGenerateVerifierAssets(args []string) error {
	fs := flag.NewFlagSet("prover generate-verifier-assets", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to the TOML config file (or set CONFIG_FILE)")
	targetFlag := fs.String("target", "", "the verifier: zig or gnark")
	modeFlag := fs.String("mode", string(backend.ProverModeFull), "the prover mode of the proofs: full or dev-partial")
	output := fs.String("output", "", "the folder to write the assets to")
	srsCanonical := fs.String("srs-canonical", "", "gnark: the KZG SRS file, canonical form")
	srsLagrange := fs.String("srs-lagrange", "", "gnark: the KZG SRS file, Lagrange form")
	unsafeSRS := fs.Bool("unsafe-srs", false, "gnark: make the keys on an SRS anyone can forge proofs with (dev only)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *output == "" {
		return errors.New("--output is required")
	}
	target, mode := conglomeration.Target(*targetFlag), backend.ProverMode(*modeFlag)
	if target != conglomeration.TargetZig && target != conglomeration.TargetGnark {
		return fmt.Errorf("--target must be %s or %s, got %q", conglomeration.TargetZig, conglomeration.TargetGnark, *targetFlag)
	}
	if err := os.MkdirAll(*output, 0o750); err != nil {
		return err
	}
	zigPath := filepath.Join(*output, string(mode)+"_zig.zig")

	switch mode {
	case backend.ProverModeDevPartial:
		if target != conglomeration.TargetZig {
			return fmt.Errorf("the %s assets of %s: %w", target, mode, backend.ErrNotImplemented)
		}
		sys, err := devmode.NewSystem()
		if err != nil {
			return err
		}
		src, err := zig.EmitSystem(sys, assetsGeneratedBy)
		if err != nil {
			return err
		}
		return os.WriteFile(zigPath, src, 0o600)
	case backend.ProverModeFull:
	default:
		return fmt.Errorf("--mode must be %s or %s, got %q", backend.ProverModeFull, backend.ProverModeDevPartial, *modeFlag)
	}

	cfg, _, err := loadConfig(*configPath)
	if err != nil {
		return err
	}
	core, err := backend.New(backend.Config{
		Mode: mode, GuestsDir: cfg.GuestsDir, ShardSize: cfg.ShardSize, Targets: []conglomeration.Target{target},
	})
	if err != nil {
		return fmt.Errorf("building prover core: %w", err)
	}
	tree := core.Tree()
	if tree == nil {
		return errors.New("full has no conglomeration tree without shard_size")
	}
	if target == conglomeration.TargetZig {
		return tree.WriteZigVerifier(zigPath, assetsGeneratedBy)
	}
	var srs gnarkwrap.SRS
	switch {
	case *unsafeSRS:
		srs = gnarkwrap.UnsafeSRS
	case *srsCanonical != "" && *srsLagrange != "":
		srs = gnarkwrap.FileSRS(*srsCanonical, *srsLagrange)
	default:
		return errors.New("the gnark setup needs --srs-canonical and --srs-lagrange (or --unsafe-srs, dev only)")
	}
	return tree.SetupGnarkWrapper(*output, srs)
}
