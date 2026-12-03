package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/conglomeration/gnarkwrap"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets/zig"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
)

const assetsGeneratedBy = "prover generate-verifier-assets"

// runGenerateVerifierAssets writes to --output what the verifier of a target
// needs for the proofs of a mode:
//
//	zig    <mode>_zig.zig, the system verifier-ray is built with
//	gnark  the keys and the Solidity verifier of the wrapper circuit (full only)
//
// The system of full is the conglomeration root of the target, which follows
// from the config (shard_size): the assets only match the proofs of a prover
// with the same config. In dev-partial it is the devmode system.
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
	target, mode := backend.VerifierTarget(*targetFlag), backend.ProverMode(*modeFlag)
	if target != backend.TargetZig && target != backend.TargetGnark {
		return fmt.Errorf("--target must be %s or %s, got %q", backend.TargetZig, backend.TargetGnark, *targetFlag)
	}

	var sys *wiop.System
	switch mode {
	case backend.ProverModeDevPartial:
		if target != backend.TargetZig {
			return fmt.Errorf("the %s assets of %s: %w", target, mode, backend.ErrNotImplemented)
		}
		var err error
		if sys, err = devmode.NewSystem(); err != nil {
			return err
		}
	case backend.ProverModeFull:
		cfg, _, err := loadConfig(*configPath)
		if err != nil {
			return err
		}
		core, err := backend.New(backend.Config{
			Mode: mode, GuestsDir: cfg.GuestsDir, ShardSize: cfg.ShardSize, Targets: []backend.VerifierTarget{target},
		})
		if err != nil {
			return fmt.Errorf("building prover core: %w", err)
		}
		if sys, err = core.RootSystem(target); err != nil {
			return err
		}
	default:
		return fmt.Errorf("--mode must be %s or %s, got %q", backend.ProverModeFull, backend.ProverModeDevPartial, *modeFlag)
	}

	if target == backend.TargetZig {
		src, err := zig.EmitSystem(sys, assetsGeneratedBy)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(*output, 0o750); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(*output, string(mode)+"_zig.zig"), src, 0o600)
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
	wrapper, err := gnarkwrap.Setup(sys, srs)
	if err != nil {
		return err
	}
	return wrapper.WriteTo(*output)
}
