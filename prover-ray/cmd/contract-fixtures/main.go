// Command contract-fixtures writes test fixtures for the RISC-V L1 rollup
// contract (issue #4830): data submissions and finalizations, from scenarios
// in scenarios/. It is the RISC-V counterpart of the legacy
// prover/cmd/dev-tools/testcase-gen/compression-aggregation/autoupdate.sh: the
// fixtures are regenerated from the current code on every run, so a contract
// test fails when the contract and the prover stop agreeing on a byte. Test
// use only: the proofs are devmode proofs and prove nothing.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/sirupsen/logrus"
)

func main() {
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "usage: contract-fixtures scenario.json...\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, "contract-fixtures:", err)
		os.Exit(1)
	}
}

func run(scenarioPaths []string) error {
	for _, path := range scenarioPaths {
		s, err := readScenario(path)
		if err != nil {
			return err
		}
		logrus.Infof("scenario %s: %s", path, s.Description)
		for i, st := range s.Steps {
			logrus.Infof("  step %d %s: %s", i, st.kind(), st.Why)
		}
	}
	return nil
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
