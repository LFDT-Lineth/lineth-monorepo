package gnark

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark/backend/plonk"
	gnarkio "github.com/consensys/gnark/io"
)

// The file names of the assets in a directory written by
// [Wrapper.WriteAssets].
const (
	CircuitFile      = "circuit.bin"
	ProvingKeyFile   = "proving_key.bin"
	VerifyingKeyFile = "verifying_key.bin"
	VerifierFile     = "Verifier.sol"
)

// ioBufferSize is the buffer size for reading and writing assets. The keys of
// a real root wrapper are tens of GB, so a large buffer cuts syscalls.
const ioBufferSize = 512 * 1024 * 1024

// WriteAssets writes the compiled circuit, the proving key, the verifying key
// and the Solidity verifier to dir, creating it if needed. The circuit and
// keys use the raw (uncompressed) encoding, which loads fastest.
//
// The proving key should move to a dump format, which loads faster still,
// once gnark has one for PLONK, as gnark-crypto has for the KZG SRS.
func (w *Wrapper) WriteAssets(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("gnark: creating %q: %w", dir, err)
	}
	for name, object := range map[string]any{
		CircuitFile:      w.ccs,
		ProvingKeyFile:   w.pk,
		VerifyingKeyFile: w.VerifyingKey(),
	} {
		if err := writeFile(filepath.Join(dir, name), writeRaw(object)); err != nil {
			return err
		}
	}
	// The Solidity verifier uses gnark's default export options. They are to
	// be set (pragma version, …) to match the contracts once the verifier is
	// wired into them.
	return writeFile(filepath.Join(dir, VerifierFile), func(out io.Writer) error {
		return w.VerifyingKey().ExportSolidity(out)
	})
}

// LoadAssets reads the compiled circuit and the proving key that
// [Wrapper.WriteAssets] wrote to dir, for the wrapper of sys. It does not
// check that they belong together: [Wrapper.Prove] verifies its proof against
// the verifying key the proving key carries, so a proving key of another
// circuit fails there, but not one of another setup of this circuit.
func LoadAssets(sys *wiop.System, dir string) (*Wrapper, error) {
	ccs := plonk.NewCS(ecc.BLS12_381)
	if err := readFile(filepath.Join(dir, CircuitFile), readRaw(ccs)); err != nil {
		return nil, err
	}
	pk := plonk.NewProvingKey(ecc.BLS12_381)
	if err := readFile(filepath.Join(dir, ProvingKeyFile), readRaw(pk)); err != nil {
		return nil, err
	}
	return &Wrapper{circuit: allocate(sys), ccs: ccs, pk: pk}, nil
}

// LoadVerifyingKey reads the verifying key that [Wrapper.WriteAssets] wrote to
// dir.
func LoadVerifyingKey(dir string) (plonk.VerifyingKey, error) {
	vk := plonk.NewVerifyingKey(ecc.BLS12_381)
	if err := readFile(filepath.Join(dir, VerifyingKeyFile), readRaw(vk)); err != nil {
		return nil, err
	}
	return vk, nil
}

// writeRaw returns the raw encoder of object, falling back to its default
// encoding when it has no raw one.
func writeRaw(object any) func(io.Writer) error {
	return func(w io.Writer) error {
		var err error
		switch v := object.(type) {
		case gnarkio.WriterRawTo:
			_, err = v.WriteRawTo(w)
		case io.WriterTo:
			_, err = v.WriteTo(w)
		default:
			panic(fmt.Sprintf("gnark: cannot encode a %T", object))
		}
		return err
	}
}

// readRaw returns the decoder of what [writeRaw] wrote for into. It skips the
// subgroup checks: the assets are our own.
func readRaw(into any) func(io.Reader) error {
	return func(r io.Reader) error {
		var err error
		switch v := into.(type) {
		case gnarkio.UnsafeReaderFrom:
			_, err = v.UnsafeReadFrom(r)
		case io.ReaderFrom:
			_, err = v.ReadFrom(r)
		default:
			panic(fmt.Sprintf("gnark: cannot decode a %T", into))
		}
		return err
	}
}

// writeFile creates path and writes it through a large buffer.
func writeFile(path string, write func(io.Writer) error) (err error) {
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("gnark: creating %q: %w", path, err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	buf := bufio.NewWriterSize(f, ioBufferSize)
	if err := write(buf); err != nil {
		return fmt.Errorf("gnark: writing %q: %w", path, err)
	}
	if err := buf.Flush(); err != nil {
		return fmt.Errorf("gnark: writing %q: %w", path, err)
	}
	return nil
}

// readFile opens path and reads it through a large buffer.
func readFile(path string, read func(io.Reader) error) (err error) {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("gnark: opening %q: %w", path, err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	if err := read(bufio.NewReaderSize(f, ioBufferSize)); err != nil {
		return fmt.Errorf("gnark: reading %q: %w", path, err)
	}
	return nil
}
