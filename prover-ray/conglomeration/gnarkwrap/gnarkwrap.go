// Package gnarkwrap proves, with PLONK over BN254, that a proof of the
// conglomeration root verifies: the proof of an aggregation job, which L1
// reads. The circuit is [wiop.WrapperCircuit] over the root's system, compiled
// for the gnark target; its public inputs are the packed guest output and the
// packed program VK, as in the devmode gnark circuit.
//
// The keys come from a setup, made once per root system and written to an
// assets folder with the Solidity verifier; the prover loads them from there.
package gnarkwrap

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/zkcdriver/risc5"
	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark-crypto/kzg"
	"github.com/consensys/gnark/backend/plonk"
	plonkbn254 "github.com/consensys/gnark/backend/plonk/bn254"
	"github.com/consensys/gnark/constraint"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/scs"
	"github.com/consensys/gnark/test/unsafekzg"
)

// The files of an assets folder.
const (
	provingKeyFile   = "wrapper.pk"
	verifyingKeyFile = "wrapper.vk"
	solidityFile     = "WrapperVerifier.sol"
	manifestFile     = "wrapper.json"
)

// SRS returns the KZG SRS of a circuit, in canonical and Lagrange form.
type SRS func(ccs constraint.ConstraintSystem) (canonical, lagrange kzg.SRS, err error)

// UnsafeSRS is an SRS from a fixed seed: the keys are the same on every run,
// and anyone can forge proofs under them. For tests and dev only.
func UnsafeSRS(ccs constraint.ConstraintSystem) (canonical, lagrange kzg.SRS, err error) {
	return unsafekzg.NewSRS(ccs, unsafekzg.WithToxicSeed([]byte("lineth-unsafe-gnark-wrapper")))
}

// FileSRS is the SRS in the two files, in gnark's serialization.
func FileSRS(canonicalPath, lagrangePath string) SRS {
	read := func(path string) (kzg.SRS, error) {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		srs := kzg.NewSRS(ecc.BN254)
		if _, err := srs.ReadFrom(f); err != nil {
			return nil, fmt.Errorf("reading the SRS %q: %w", path, err)
		}
		return srs, nil
	}
	return func(constraint.ConstraintSystem) (kzg.SRS, kzg.SRS, error) {
		canonical, err := read(canonicalPath)
		if err != nil {
			return nil, nil, err
		}
		lagrange, err := read(lagrangePath)
		if err != nil {
			return nil, nil, err
		}
		return canonical, lagrange, nil
	}
}

// Wrapper is the wrapper circuit of one root system, with its keys.
type Wrapper struct {
	sys *wiop.System
	ccs constraint.ConstraintSystem
	pk  plonk.ProvingKey
	vk  plonk.VerifyingKey
}

// manifest names the circuit the keys of an assets folder were made for.
type manifest struct {
	// RootKey is the setup commitment of the root system.
	RootKey string `json:"rootKey"`
	// The sizes of the compiled circuit.
	Constraints int `json:"constraints"`
	Public      int `json:"public"`
	Secret      int `json:"secret"`
}

func (w *Wrapper) manifest() manifest {
	key := field.OctupletToBytes(w.sys.PrecomputedCommitment)
	return manifest{
		RootKey:     "0x" + hex.EncodeToString(key[:]),
		Constraints: w.ccs.GetNbConstraints(),
		Public:      w.ccs.GetNbPublicVariables(),
		Secret:      w.ccs.GetNbSecretVariables(),
	}
}

// circuit allocates the wrapper circuit of w's system.
func (w *Wrapper) circuit() *wiop.WrapperCircuit {
	return wiop.AllocateWrapperCircuit(w.sys, risc5.GuestPublicOutputsPI, risc5.ProgramVKPI)
}

// compile compiles the wrapper circuit of sys, a root system compiled for the
// gnark target.
func compile(sys *wiop.System) (w *Wrapper, err error) {
	// The allocation panics on a system the circuit does not support.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("gnarkwrap: allocating the wrapper circuit: %v", r)
		}
	}()
	w = &Wrapper{sys: sys}
	if w.ccs, err = frontend.Compile(ecc.BN254.ScalarField(), scs.NewBuilder, w.circuit()); err != nil {
		return nil, fmt.Errorf("gnarkwrap: compiling the wrapper circuit: %w", err)
	}
	return w, nil
}

// Setup compiles the wrapper circuit of sys and makes its keys on srs.
func Setup(sys *wiop.System, srs SRS) (*Wrapper, error) {
	w, err := compile(sys)
	if err != nil {
		return nil, err
	}
	canonical, lagrange, err := srs(w.ccs)
	if err != nil {
		return nil, fmt.Errorf("gnarkwrap: the KZG SRS: %w", err)
	}
	if w.pk, w.vk, err = plonk.Setup(w.ccs, canonical, lagrange); err != nil {
		return nil, fmt.Errorf("gnarkwrap: PLONK setup: %w", err)
	}
	return w, nil
}

// WriteTo writes the keys, the Solidity verifier and the manifest to dir.
func (w *Wrapper) WriteTo(dir string) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	write := func(name string, fill func(f *os.File) error) error {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		if err := fill(f); err != nil {
			f.Close()
			return fmt.Errorf("gnarkwrap: writing %s: %w", name, err)
		}
		return f.Close()
	}
	m, err := json.MarshalIndent(w.manifest(), "", "  ")
	if err != nil {
		return err
	}
	return errors.Join(
		write(provingKeyFile, func(f *os.File) error { _, err := w.pk.WriteRawTo(f); return err }),
		write(verifyingKeyFile, func(f *os.File) error { _, err := w.vk.WriteTo(f); return err }),
		write(solidityFile, func(f *os.File) error { return w.vk.ExportSolidity(f) }),
		write(manifestFile, func(f *os.File) error { _, err := f.Write(m); return err }),
	)
}

// Load compiles the wrapper circuit of sys and reads its keys from dir. It
// fails if the keys of dir were made for another circuit.
func Load(sys *wiop.System, dir string) (*Wrapper, error) {
	raw, err := os.ReadFile(filepath.Join(dir, manifestFile))
	if err != nil {
		return nil, fmt.Errorf("gnarkwrap: %w", err)
	}
	var want manifest
	if err := json.Unmarshal(raw, &want); err != nil {
		return nil, fmt.Errorf("gnarkwrap: reading %s: %w", manifestFile, err)
	}
	w, err := compile(sys)
	if err != nil {
		return nil, err
	}
	if got := w.manifest(); got != want {
		return nil, fmt.Errorf("gnarkwrap: the keys of %q are of another circuit: %+v, this prover's is %+v", dir, want, got)
	}
	w.pk, w.vk = plonk.NewProvingKey(ecc.BN254), plonk.NewVerifyingKey(ecc.BN254)
	read := func(name string, fill func(f *os.File) error) error {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return fmt.Errorf("gnarkwrap: %w", err)
		}
		defer f.Close()
		if err := fill(f); err != nil {
			return fmt.Errorf("gnarkwrap: reading %s: %w", name, err)
		}
		return nil
	}
	if err := read(provingKeyFile, func(f *os.File) error { _, err := w.pk.ReadFrom(f); return err }); err != nil {
		return nil, err
	}
	if err := read(verifyingKeyFile, func(f *os.File) error { _, err := w.vk.ReadFrom(f); return err }); err != nil {
		return nil, err
	}
	return w, nil
}

// Prove proves that proof, a proof of the root system for the public inputs
// pub, verifies, checks the PLONK proof under the verifying key and returns
// it in the layout the Solidity verifier reads.
func (w *Wrapper) Prove(proof wiop.Proof, pub wiop.PublicInput) (res []byte, err error) {
	// The assignment panics on a proof that does not have the system's shape.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("gnarkwrap: assigning the wrapper circuit: %v", r)
		}
	}()
	witness, err := frontend.NewWitness(w.circuit().AssignWrapperCircuit(proof, pub), ecc.BN254.ScalarField())
	if err != nil {
		return nil, fmt.Errorf("gnarkwrap: witness: %w", err)
	}
	plonkProof, err := plonk.Prove(w.ccs, w.pk, witness)
	if err != nil {
		return nil, fmt.Errorf("gnarkwrap: PLONK prove: %w", err)
	}
	public, err := witness.Public()
	if err != nil {
		return nil, fmt.Errorf("gnarkwrap: public witness: %w", err)
	}
	if err := plonk.Verify(plonkProof, w.vk, public); err != nil {
		return nil, fmt.Errorf("gnarkwrap: verifying the PLONK proof: %w", err)
	}
	p, ok := plonkProof.(*plonkbn254.Proof)
	if !ok {
		return nil, fmt.Errorf("gnarkwrap: got a %T, want a BN254 PLONK proof", plonkProof)
	}
	return p.MarshalSolidity(), nil
}
