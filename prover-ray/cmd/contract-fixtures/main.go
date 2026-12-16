// Command contract-fixtures writes test fixtures for the RISC-V L1 rollup
// contract (issue #4830): data submissions and finalizations, from scenarios
// in scenarios/. It is the RISC-V counterpart of the legacy
// prover/cmd/dev-tools/testcase-gen/compression-aggregation/autoupdate.sh: the
// fixtures are regenerated from the current code on every run, so a contract
// test fails when the contract and the prover stop agreeing on a byte. Test
// use only: the proofs are devmode proofs and prove nothing.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/cmd/contract-fixtures/internal/aggregation"
	goethkzg "github.com/crate-crypto/go-eth-kzg"
	"github.com/sirupsen/logrus"
)

// verifierName is the contract name of the generated Solidity verifier.
const verifierName = "TestPlonkVerifierRiscVDev"

func main() {
	var (
		guestDir = flag.String("guest-dir", "", "directory holding the one staged rollup-aggregation-v<program id>.elf")
		out      = flag.String("out", ".", "directory to write the fixtures to, one sub-directory per scenario")
		verifier = flag.String("verifier-dir", ".", "directory to write "+verifierName+".sol to")
	)
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(),
			"usage: contract-fixtures -guest-dir dir [-out dir] [-verifier-dir dir] scenario.json...\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 || *guestDir == "" {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(context.Background(), *guestDir, *out, *verifier, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "contract-fixtures:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, guestDir, out, verifierDir string, scenarioPaths []string) error {
	guest, err := aggregation.FindGuest(guestDir)
	if err != nil {
		return err
	}
	logrus.Infof("aggregation guest: program id %s", hexOf(guest.ProgramID[:]))
	kzg, err := goethkzg.NewContext4096Secure()
	if err != nil {
		return fmt.Errorf("kzg setup: %w", err)
	}
	for _, path := range scenarioPaths {
		s, err := readScenario(path)
		if err != nil {
			return err
		}
		logrus.Infof("scenario %s: %s", path, s.Description)
		for i, st := range s.Steps {
			logrus.Infof("  step %d %s: %s", i, st.kind(), st.Why)
		}
		fixtures, err := generate(ctx, s, guest, kzg)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		dir := filepath.Join(out, strings.TrimSuffix(filepath.Base(path), ".json"))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		for _, f := range fixtures {
			if err := writeJSON(filepath.Join(dir, f.Name+".json"), f.Body); err != nil {
				return err
			}
		}
	}
	sol, err := devVerifierSolidity(verifierName)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(verifierDir, verifierName+".sol"), sol, 0o600)
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

// kind names the step's L1 call, for the logs and the fixture file names.
func (st Step) kind() string {
	switch {
	case st.SubmitBlobs != nil:
		return "submission-blobs"
	case st.SubmitCalldata != nil:
		return "submission-calldata"
	default:
		return "finalization"
	}
}
