// Package verifier verifies a child proof inside a program of the recursion
// machine (package recursion): the child system's wiop verifier, rewritten in
// the machine's instructions, so that the outer proof of the program proves
// the child proof verified. It plays the role wiop.VerifierCircuit plays in
// gnark.
//
// A Verifier is used in two phases:
//
//   - Building the program (once): Define allocates the input cells that
//     hold a child proof, adds the instructions that verify it and returns
//     its public inputs as cells the program builds on.
//   - Proving (per child proof): the host calls Assign to turn the child
//     proof into the values of those input cells; Program.Execute computes
//     the full witness from them, and Program.Prove proves it.
//
// A proof is verified under a key, its system's setup commitment
// (wiop.System.PrecomputedCommitment), held in a digest cell of the program:
// a constant, or a value the program computes, so that one program can
// verify proofs of several systems of the same shape, itself included. The
// key is only the Merkle root of the precomputed batch: the machine's
// programs share the chips' constraints and differ in their setup columns and
// heights, so a size-oblivious verifier (pcs.WithSizeOblivious), which takes
// the heights of the child's modules as data, in cells that go with the
// commitment's ([Key]), verifies every program with the same chips and
// columns under its key, as [New] does. A static verifier, of one shape (module
// heights, rounds, PCS geometry), would be cheaper, as a later optimisation:
// a program verifying proofs of itself must then be padded to the shape its
// verifier was built for, which is only known after compiling, so the
// constructor would take a shape, not a system, and the machine a target
// shape to pad to.
//
// Define verifies unconditionally. A program with a slot it does not use
// fills it with a proof that verifies (the node program copies its first
// child) and leaves the slot's values out of its own computation.
//
// [New], the production constructor, is the wiop verifier written in the
// machine's instructions (recursion.NewVerifierUnder); dev and test code may
// use verifiertest.NewMock instead, which is not sound. Like
// wiop.AllocateVerifierCircuit, New's Define fails on a system registering a
// verifier action it cannot run in the machine, rather than drop the check.
package verifier

import (
	"errors"
	"fmt"
	"math/bits"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
)

// Constructor returns the verifier of the proofs of the systems of sys's
// shape: [New] in production, verifiertest.NewMock in tests. Code that builds
// programs takes a Constructor, so that only its caller chooses the mock.
type Constructor func(sys *wiop.System) (Verifier, error)

// New returns the verifier of the proofs of the systems of sys's shape: the
// in-machine wiop verifier (recursion.NewVerifierUnder), built for sys at
// every [Verifier.Define]. sys must be compiled (compilers.CompileFull); with
// heights in the key, size-oblivious (pcs.WithSizeOblivious), as the node
// programs are. What the machine cannot verify is reported by Define.
func New(sys *wiop.System) (Verifier, error) {
	if sys == nil {
		return nil, errors.New("verifier: no system")
	}
	return &wiopVerifier{sys: sys}, nil
}

// wiopVerifier is the [Verifier] of [New]: a recursion.Verifier per Define,
// all of the same inputs, the first of which lays the proofs out.
type wiopVerifier struct {
	sys     *wiop.System
	first   *recursion.Verifier
	heights bool // whether the first Define took the heights from its key
}

// Define implements [Verifier]: it builds the wiop verifier of sys under key.
// Every call must give the heights, or none.
func (v *wiopVerifier) Define(m *recursion.Machine, key Key) ([]int, error) {
	heights := key.Heights != nil
	if v.first != nil && heights != v.heights {
		return nil, errors.New("verifier: a key with heights and one without")
	}
	rv, err := recursion.NewVerifierUnder(m, v.sys, recursion.VerifierKey{Root: key.Root, Heights: key.Heights})
	if err != nil {
		return nil, fmt.Errorf("verifier: %w", err)
	}
	if v.first == nil {
		v.first, v.heights = rv, heights
	}
	return rv.PublicInputs(), nil
}

// Assign implements [Verifier]: the inputs of a proof of sys, a system of the
// verifier's shape (recursion.Verifier.InputsOf), at sys's heights.
func (v *wiopVerifier) Assign(sys *wiop.System, proof wiop.Proof, pub wiop.PublicInput) ([]recursion.Cell, error) {
	if v.first == nil {
		return nil, errors.New("verifier: Assign before Define")
	}
	if sys == nil {
		return nil, errors.New("verifier: no system")
	}
	return v.first.InputsOf(sys, proof, pub)
}

// Key is what a proof is verified under, as cells of the program: Root, the
// digest cell of the child system's setup commitment, and Heights, the scalar
// cells of the log sizes of the child system's sized modules, in module
// order ([LogHeights]). With nil Heights, the sizes are those of the system
// the verifier was built for.
//
// The heights go with the root because the root, the Merkle root of the setup
// columns, does not hold them as values: a program that takes the root from
// its prover takes the heights with it and binds both together (the node
// programs' key box, see package node).
type Key struct {
	Root    int
	Heights []int
}

// LogHeights returns the log sizes of the modules of sys, in module order:
// the values of [Key.Heights] for a proof of sys.
func LogHeights(sys *wiop.System) []int {
	res := make([]int, len(sys.Modules))
	for k, mod := range sys.Modules {
		res[k] = bits.TrailingZeros(uint(mod.Size()))
	}
	return res
}

// Verifier verifies, inside a program, the proofs of the systems of one
// shape.
type Verifier interface {
	// Define allocates on m the input cells of one whole child proof (its
	// public inputs, round commitments, opened values and Merkle paths), no
	// other input and the same ones at every call, and adds the child's wiop
	// verifier on them, in machine instructions, under key: it replays the
	// transcript to derive the coins, runs the verifier actions and checks
	// the PCS openings. The transcript is the one the child's prover ran,
	// which does not absorb the key (#4510): a program that takes the key
	// from its prover must fix it by other means, as the node programs do
	// with their key box, which the root pins. It returns the proof's public
	// inputs as cells, in the child system's order.
	Define(m *recursion.Machine, key Key) ([]int, error)

	// Assign, for the host, turns a proof of sys and its public inputs into
	// the values of the cells Define allocates, in their order. It only lays
	// the proof out; the proof is verified by Define, inside the program,
	// under sys's key.
	Assign(sys *wiop.System, proof wiop.Proof, pub wiop.PublicInput) ([]recursion.Cell, error)
}

// AssertEqDigest asserts that the cells a and b hold the same digest (all 8
// lanes). Machine.AssertEqE6 compares 6 lanes, so the digests are compared as
// two overlapping E6 values, lanes 0..5 and 2..7.
func AssertEqDigest(m *recursion.Machine, a, b int) {
	for _, off := range []int{0, recursion.KindDigest - recursion.KindE6} {
		m.AssertEqE6(m.Lanes(a, off, recursion.KindE6), m.Lanes(b, off, recursion.KindE6))
	}
}
