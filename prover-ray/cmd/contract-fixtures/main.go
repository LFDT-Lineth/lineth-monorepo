// Command contract-fixtures writes test fixtures for the RISC-V L1 rollup
// contract (issue #4830): data submissions and finalizations, from scenarios
// in scenarios/. It is the RISC-V counterpart of the legacy
// prover/cmd/dev-tools/testcase-gen/compression-aggregation/autoupdate.sh: the
// fixtures are regenerated from the current code on every run, so a contract
// test fails when the contract and the prover stop agreeing on a byte. Test
// use only: the proofs are devmode proofs and prove nothing.
package main

import (
	"bytes"
	"context"
	"encoding/hex"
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
	sol, err := devVerifierSolidity(verifierName)
	if err != nil {
		return err
	}
	solPath := filepath.Join(verifierDir, verifierName+".sol")
	old, err := os.ReadFile(solPath)
	sameVerifier := err == nil && bytes.Equal(old, sol)
	for _, path := range scenarioPaths {
		s, err := readScenario(path)
		if err != nil {
			return err
		}
		logrus.Infof("scenario %s: %s", path, s.Description)
		for i, st := range s.Steps {
			logrus.Infof("  step %d %s: %s", i, st.kind(), st.Why)
		}
		dir := filepath.Join(out, strings.TrimSuffix(filepath.Base(path), ".json"))
		var previous previousProof
		if sameVerifier {
			previous = func(name string, inputs [2]string) []byte { return writtenProof(dir, name, inputs) }
		}
		fixtures, err := generate(ctx, s, guest, kzg, previous)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		// Replace the directory, so a removed step leaves no fixture behind.
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		for _, f := range fixtures {
			if err := writeJSON(filepath.Join(dir, f.Name+".json"), f.Body); err != nil {
				return err
			}
		}
	}
	return os.WriteFile(solPath, sol, 0o600)
}

// writtenProof returns the proof of the finalization fixture dir/name.json
// when its public inputs are inputs, or nil. With the same verifier, checked
// by the caller, a PLONK proof stays valid for the same public inputs.
func writtenProof(dir, name string, inputs [2]string) []byte {
	b, err := os.ReadFile(filepath.Join(dir, name+".json"))
	if err != nil {
		return nil
	}
	var f struct {
		SnarkPublicInputs [2]string `json:"snarkPublicInputs"`
		Response          struct {
			Proof string `json:"proof"`
		} `json:"response"`
	}
	if json.Unmarshal(b, &f) != nil || f.SnarkPublicInputs != inputs {
		return nil
	}
	proof, err := hex.DecodeString(strings.TrimPrefix(f.Response.Proof, "0x"))
	if err != nil || len(proof) == 0 {
		return nil
	}
	logrus.Infof("  %s: same verifier and public inputs, keeping its proof", name)
	return proof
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
