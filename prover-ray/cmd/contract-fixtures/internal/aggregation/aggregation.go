// Package aggregation runs the real rollup-aggregation guest for the
// contract-fixtures tool (issue #4830, option C).
//
// The finalization values of a fixture (the public-input hash, the L2→L1
// roots, the messaging offsets, the bridge rolling hash, the program VKs) are
// not computed by a Go copy of the spec. They come from the production
// aggregation guest, run in prover-ray's dev-zkvm mode on made-up rollup
// proofs ([BuildRequest]): the guest executes under the zkc interpreter,
// checks each inner devmode proof, and prover-ray wraps its output in a dev
// PLONK proof that L1's dev verifier accepts.
//
// The guest is found in a guests folder, as prover-ray finds it in the
// dev-zkvm stack. Stage it with the existing script:
//
//	GUEST=rollup-aggregation prover-ray/scripts/stage-guest.sh <dir> [artifacts dir]
//
// With no artifacts dir it builds the guest from this checkout (needs
// `make -C riscv-guests install-deps`); with one, it takes the ELF from there
// (CI restores it from the guest build cache).
package aggregation

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/backend"
	"github.com/sirupsen/logrus"
)

// guestName is the release name prefix of the aggregation guest's ELF:
// rollup-aggregation-v<version>-<program id>.elf (backend/guests.Store).
const guestName = "rollup-aggregation"

// Guest is a staged aggregation guest: the folder that holds its ELF, and its
// Program ID (keccak256 of the ELF).
type Guest struct {
	Dir       string
	ProgramID [32]byte
}

// FindGuest returns the one aggregation guest staged in dir. It reads the
// Program ID from the file name; [Run] checks it against the ELF's bytes.
// Exactly one is required: with two, the fixtures would depend on which one
// was picked.
func FindGuest(dir string) (Guest, error) {
	matches, err := filepath.Glob(filepath.Join(dir, guestName+"-v*.elf"))
	if err != nil {
		return Guest{}, err
	}
	if len(matches) != 1 {
		return Guest{}, fmt.Errorf(
			"want exactly one %s ELF in %s, found %d (stage it with prover-ray/scripts/stage-guest.sh)",
			guestName, dir, len(matches))
	}
	base := strings.TrimSuffix(filepath.Base(matches[0]), ".elf")
	id, err := hex.DecodeString(base[strings.LastIndex(base, "-")+1:])
	if err != nil || len(id) != 32 {
		return Guest{}, fmt.Errorf("unexpected ELF name %s: want <guest>-v<version>-<64 hex digits>.elf",
			filepath.Base(matches[0]))
	}
	g := Guest{Dir: dir}
	copy(g.ProgramID[:], id)
	return g, nil
}

// Output is what one aggregation run gives a finalization fixture.
type Output struct {
	// VerifierHash is the VERIFIER_HASH() of the L1 verifier the prover says
	// checks Proof, the response's verifierHash.
	VerifierHash [32]byte
	// PublicInputs are the guest's public inputs, decoded by prover-ray.
	PublicInputs backend.AggregationPublicInputs
	// GuestOutput is the guest's raw output: the output hash, then its frame.
	GuestOutput []byte
	// Proof is the dev PLONK proof for L1, in the gnark Solidity layout. Its
	// bytes differ on every run: gnark blinds with crypto/rand.
	Proof []byte
	// ProgramVK is the aggregation program VK; reduced mod r, it is the
	// proof's second public input. In dev-zkvm it is derived from the guest's
	// Program ID, so it changes whenever the guest's ELF changes.
	ProgramVK [32]byte
}

// Run proves one aggregation request with the real guest in dev-zkvm.
// request is the SSZ aggregation input ([BuildRequest]).
func Run(ctx context.Context, g Guest, request []byte) (Output, error) {
	core, err := backend.New(backend.Config{Mode: backend.ProverModeDevZkVM, GuestsDir: g.Dir})
	if err != nil {
		return Output{}, fmt.Errorf("building the dev-zkvm prover: %w", err)
	}

	start := time.Now()
	res := core.Prove(ctx, backend.Job{
		ID:             "contract-fixtures",
		Type:           backend.ProofTypeRollupAggregation,
		GuestProgramID: g.ProgramID,
		Payload:        request,
	})
	if res.Status != backend.ResultStatusOK {
		err := res.Err
		if err == nil {
			err = errors.New("no error reported")
		}
		return Output{}, fmt.Errorf("aggregation guest 0x%x: status %s: %w", g.ProgramID, res.Status, err)
	}

	pi := res.AggregationPublicInputs
	logrus.Infof("aggregation guest 0x%x: blocks up to %d, %d L2→L1 roots, offsets %v, took %s",
		g.ProgramID, pi.EndBlockNumber, len(pi.L2L1Roots), pi.L2MessagingBlocksOffsets,
		time.Since(start).Round(time.Millisecond))

	return Output{
		PublicInputs: pi,
		GuestOutput:  res.GuestOutput,
		Proof:        res.ProofBytes,
		ProgramVK:    res.ProgramVK,
		VerifierHash: res.VerifierHash,
	}, nil
}
