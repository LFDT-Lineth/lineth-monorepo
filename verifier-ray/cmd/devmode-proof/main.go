// Command devmode-proof builds the minimal devmode arithmetization circuit from
// prover-ray/backend/devmode and runs in one of two modes.
//
// By default it proves one deterministic 40-cell statement and writes:
//   - testdata/generated/devmode_system.zig: the verifier's compiled system
//   - testdata/devmode_proof_image.bin: the single proof image relocated for GuestBase
//
// With -zig-only it writes only devmode_system.zig.
//
// With -prove it writes no files and serves proofs: it reads one request per line from stdin, the
// 32-byte public-input hash and the 32-byte program VK, each as 64 hex digits, separated by one
// space. The devmode public input of a request is the 32 bytes of the hash, one cell each, followed
// by the 8 big-endian 32-bit limbs of the VK. For each request it writes the proof image encoded for
// devmode.GuestBase to stdout, behind its length as 4 big-endian bytes. The system is built once,
// before the first request. A malformed request, or a VK limb that is not a canonical KoalaBear
// element, ends the process with a message on stderr and a nonzero status.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend/devmode"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/targets/zig"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/proofserialization"
)

const (
	generatedBy               = "verifier-ray/cmd/devmode-proof"
	generatedDevmodeZigPath   = "../../testdata/generated/devmode_system.zig"
	generatedDevmodeProofPath = "../../testdata/devmode_proof_image.bin"
)

func main() {
	zigOnly := flag.Bool("zig-only", false, "write only devmode_system.zig (skip proving and proof image emission)")
	proveRequests := flag.Bool("prove", false, "prove the statements read from stdin and write their proof images to stdout, writing no files")
	flag.Parse()

	if *proveRequests && *zigOnly {
		fmt.Fprintln(os.Stderr, "devmode-proof: -prove and -zig-only are mutually exclusive")
		os.Exit(2)
	}

	var err error
	if *proveRequests {
		err = serve(os.Stdin, os.Stdout)
	} else {
		err = run(*zigOnly)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "devmode-proof:", err)
		os.Exit(1)
	}
}

func run(zigOnly bool) error {
	if zigOnly {
		sys, err := devmode.NewSystem()
		if err != nil {
			return fmt.Errorf("devmode.NewSystem: %w", err)
		}
		return writeSystemZig(sys)
	}

	artifacts, err := BuildDevmodeHonestArtifacts()
	if err != nil {
		return fmt.Errorf("building devmode honest artifacts: %w", err)
	}
	// Written before the image: EmitSystemZig fails closed on any verifier action the Zig
	// verifier does not enforce, so no image is written for such a system.
	if err := writeSystemZig(artifacts.System); err != nil {
		return err
	}

	proofImage, err := proofserialization.Encode(artifacts.VerifyInput, proofserialization.GuestBase)
	if err != nil {
		return fmt.Errorf("encoding proof image: %w", err)
	}
	written, err := writeFileIfChanged(generatedDevmodeProofPath, proofImage)
	if err != nil {
		return err
	}
	if written {
		fmt.Printf("wrote %s (%d bytes)\n", generatedDevmodeProofPath, len(proofImage))
	}
	return nil
}

func writeSystemZig(sys *wiop.System) error {
	src, err := zig.EmitSystemZig(sys, generatedBy)
	if err != nil {
		return fmt.Errorf("EmitSystemZig: %w", err)
	}
	formatted, err := zigFmt(src)
	if err != nil {
		return fmt.Errorf("zig fmt %s: %w", generatedDevmodeZigPath, err)
	}
	written, err := writeFileIfChanged(generatedDevmodeZigPath, formatted)
	if err != nil {
		return err
	}
	if written {
		fmt.Println("wrote", generatedDevmodeZigPath)
	}
	return nil
}

// writeFileIfChanged writes data to path only when the file is missing or its contents differ,
// preserving the mtime on no-op runs so downstream Zig builds stay cached.
func writeFileIfChanged(path string, data []byte) (bool, error) {
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, data) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, fmt.Errorf("creating output directory: %w", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return false, fmt.Errorf("writing %s: %w", path, err)
	}
	return true, nil
}

// zigFmt formats Zig source with `zig fmt --stdin`, running the ZIG environment variable or `zig`
// on PATH.
func zigFmt(src []byte) ([]byte, error) {
	cmd := os.Getenv("ZIG")
	if cmd == "" {
		cmd = "zig"
	}
	var out, stderr bytes.Buffer
	fmtCmd := exec.Command(cmd, "fmt", "--stdin")
	fmtCmd.Stdin = bytes.NewReader(src)
	fmtCmd.Stdout = &out
	fmtCmd.Stderr = &stderr
	if err := fmtCmd.Run(); err != nil {
		return nil, fmt.Errorf("%w: %s", err, bytes.TrimSpace(stderr.Bytes()))
	}
	return out.Bytes(), nil
}
