// Command contract-fixtures writes test fixtures for the L1 rollup contract:
// data submissions and finalizations whose every hash is computed by the
// prover-ray code and the rollup spec's formulas, with devmode proofs, and the
// Solidity verifier that accepts those proofs. It is the RISC-V counterpart of
// the legacy prover's compression-aggregation autoupdate.sh: the fixtures are
// regenerated from the current code, so a contract test fails when the prover
// and the contract stop agreeing on a byte. Test use only: the proofs prove
// nothing.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	var (
		out          = flag.String("out", ".", "directory to write the fixtures to; one sub-directory per scenario")
		verifierName = flag.String("verifier-name", "TestPlonkVerifierRiscVDev",
			"contract name of the generated Solidity verifier")
	)
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "usage: contract-fixtures [-out dir] scenario.json...\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*out, *verifierName, flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "contract-fixtures:", err)
		os.Exit(1)
	}
}

func run(out, verifierName string, scenarioPaths []string) error {
	for _, path := range scenarioPaths {
		s, err := readScenario(path)
		if err != nil {
			return err
		}
		fixtures, err := generate(s)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		dir := filepath.Join(out, strings.TrimSuffix(filepath.Base(path), ".json"))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		chainConfig := chainConfigurationFixture(s.ChainConfig)
		if err := writeJSON(filepath.Join(dir, "chain-configuration.json"), chainConfig); err != nil {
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
	return os.WriteFile(filepath.Join(out, verifierName+".sol"), sol, 0o600)
}

// chainConfigurationFixture is what a test passes to the verifier's
// constructor, with the hash the verifier should then report.
func chainConfigurationFixture(c ChainConfig) any {
	return struct {
		Parameters []chainConfigurationParameter `json:"parameters"`
		Hash       hash32                        `json:"hash"`
	}{c.parameters(), c.hash()}
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}
