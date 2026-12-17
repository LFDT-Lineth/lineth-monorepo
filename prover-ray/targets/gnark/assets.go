package gnark

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark/backend/plonk"
	"github.com/consensys/gnark/backend/solidity"
	"github.com/consensys/gnark/constraint"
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

// ioBufferSize is the buffer size for reading and writing assets: large enough
// to cut syscalls on multi-GB keys without over-allocating on small dev assets.
const ioBufferSize = 4 * 1024 * 1024

// WriteCircuit writes ccs to path in raw (uncompressed) encoding and returns
// its lowercase hex SHA-256 digest computed in a single streaming pass.
func WriteCircuit(path string, ccs constraint.ConstraintSystem) (string, error) {
	return writeFile(path, writeRaw(ccs))
}

// WriteProvingKey writes pk to path in raw (uncompressed) encoding and returns
// its lowercase hex SHA-256 digest computed in a single streaming pass.
func WriteProvingKey(path string, pk plonk.ProvingKey) (string, error) {
	return writeFile(path, writeRaw(pk))
}

// WriteVerifyingKey writes vk to path in raw (uncompressed) encoding and
// returns its lowercase hex SHA-256 digest computed in a single streaming pass.
func WriteVerifyingKey(path string, vk plonk.VerifyingKey) (string, error) {
	return writeFile(path, writeRaw(vk))
}

// VerifyingKeyHash returns the canonical deterministic hash of vk formatted as
// `0x` + 64 lowercase hex characters, matching the `VERIFIER_HASH` constant
// emitted into the Solidity verifier by [WriteSolidityVerifier].
func VerifyingKeyHash(vk plonk.VerifyingKey) string {
	h := vk.Hash()
	return "0x" + hex.EncodeToString(h[:])
}

// WriteSolidityVerifier exports the Solidity verifier of vk (with the public
// `VERIFIER_HASH` constant enabled) to path and returns its lowercase hex
// SHA-256 digest computed in a single streaming pass.
//
// Other export options (pragma version, …) use gnark's defaults until the
// verifier is wired into the contracts.
func WriteSolidityVerifier(path string, vk plonk.VerifyingKey) (string, error) {
	return writeFile(path, func(out io.Writer) error {
		return vk.ExportSolidity(out, solidity.WithVerifierHash())
	})
}

// ReadCircuit reads a BN254 PLONK constraint system written by [WriteCircuit].
// When wantSHA256 is non-empty, every byte of path is hashed in the same pass
// and an error naming path is returned on mismatch.
func ReadCircuit(path, wantSHA256 string) (constraint.ConstraintSystem, error) {
	ccs := plonk.NewCS(ecc.BN254)
	if err := readFile(path, wantSHA256, readRaw(ccs)); err != nil {
		return nil, err
	}
	return ccs, nil
}

// ReadProvingKey reads a BN254 PLONK proving key written by [WriteProvingKey].
// When wantSHA256 is non-empty, every byte of path is hashed in the same pass
// and an error naming path is returned on mismatch.
func ReadProvingKey(path, wantSHA256 string) (plonk.ProvingKey, error) {
	pk := plonk.NewProvingKey(ecc.BN254)
	if err := readFile(path, wantSHA256, readRaw(pk)); err != nil {
		return nil, err
	}
	return pk, nil
}

// ReadVerifyingKey reads a BN254 PLONK verifying key written by
// [WriteVerifyingKey]. When wantSHA256 is non-empty, every byte of path is
// hashed in the same pass and an error naming path is returned on mismatch.
func ReadVerifyingKey(path, wantSHA256 string) (plonk.VerifyingKey, error) {
	vk := plonk.NewVerifyingKey(ecc.BN254)
	if err := readFile(path, wantSHA256, readRaw(vk)); err != nil {
		return nil, err
	}
	return vk, nil
}

// NormalizeSHA256Hex validates that s is a 64-character hex-encoded SHA-256
// digest and returns its lowercase canonical form.
func NormalizeSHA256Hex(s string) (string, error) {
	norm := strings.ToLower(strings.TrimSpace(s))
	if len(norm) != sha256.Size*2 {
		return "", fmt.Errorf("gnark: invalid sha256 hex %q: got %d chars, want %d", s, len(norm), sha256.Size*2)
	}
	if _, err := hex.DecodeString(norm); err != nil {
		return "", fmt.Errorf("gnark: invalid sha256 hex %q: %w", s, err)
	}
	return norm, nil
}

// HashFileSHA256 streams every byte of path and returns its lowercase hex
// SHA-256 digest. Any I/O error names path.
func HashFileSHA256(path string) (digest string, err error) {
	f, err := os.Open(path) //nolint:gosec // G703: caller-supplied asset path
	if err != nil {
		return "", fmt.Errorf("gnark: opening %q: %w", path, err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	h := sha256.New()
	if _, err := io.Copy(h, bufio.NewReaderSize(f, ioBufferSize)); err != nil {
		return "", fmt.Errorf("gnark: hashing %q: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// VerifyFileSHA256 streams every byte of path and checks its SHA-256 against
// wantSHA256 (64 hex chars, case-insensitive). Any I/O or digest error names
// path.
func VerifyFileSHA256(path, wantSHA256 string) error {
	want, err := NormalizeSHA256Hex(wantSHA256)
	if err != nil {
		return fmt.Errorf("gnark: verifying %q: %w", path, err)
	}
	got, err := HashFileSHA256(path)
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("gnark: sha256 mismatch for %q: got %s, want %s", path, got, want)
	}
	return nil
}

// LoadWrapperFiles loads the compiled circuit at ccsPath and proving key at
// pkPath for the wrapper of sys without recompiling the gnark circuit. Non-empty
// wantCCSSHA256 / wantPKSHA256 values are verified against the file bytes in
// the same streaming read pass.
func LoadWrapperFiles(sys *wiop.System, ccsPath, pkPath, wantCCSSHA256, wantPKSHA256 string) (*Wrapper, error) {
	ccs, err := ReadCircuit(ccsPath, wantCCSSHA256)
	if err != nil {
		return nil, err
	}
	pk, err := ReadProvingKey(pkPath, wantPKSHA256)
	if err != nil {
		return nil, err
	}
	return NewWrapper(sys, ccs, pk), nil
}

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
	if _, err := WriteCircuit(filepath.Join(dir, CircuitFile), w.ccs); err != nil {
		return err
	}
	if _, err := WriteProvingKey(filepath.Join(dir, ProvingKeyFile), w.pk); err != nil {
		return err
	}
	vk := w.VerifyingKey()
	if _, err := WriteVerifyingKey(filepath.Join(dir, VerifyingKeyFile), vk); err != nil {
		return err
	}
	_, err := WriteSolidityVerifier(filepath.Join(dir, VerifierFile), vk)
	return err
}

// LoadAssets reads the compiled circuit and the proving key that
// [Wrapper.WriteAssets] wrote to dir, for the wrapper of sys. It does not
// check that they belong together: [Wrapper.Prove] verifies its proof against
// the verifying key the proving key carries, so a proving key of another
// circuit fails there, but not one of another setup of this circuit.
func LoadAssets(sys *wiop.System, dir string) (*Wrapper, error) {
	return LoadWrapperFiles(
		sys,
		filepath.Join(dir, CircuitFile),
		filepath.Join(dir, ProvingKeyFile),
		"",
		"",
	)
}

// LoadVerifyingKey reads the verifying key that [Wrapper.WriteAssets] wrote to
// dir.
func LoadVerifyingKey(dir string) (plonk.VerifyingKey, error) {
	return ReadVerifyingKey(filepath.Join(dir, VerifyingKeyFile), "")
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

// writeFile creates path, writes it through a buffered stream while computing
// its SHA-256 digest in a single pass, and returns the lowercase hex digest.
func writeFile(path string, write func(io.Writer) error) (digest string, err error) {
	f, err := os.Create(path)
	if err != nil {
		return "", fmt.Errorf("gnark: creating %q: %w", path, err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	buf := bufio.NewWriterSize(f, ioBufferSize)
	h := sha256.New()
	if err := write(io.MultiWriter(buf, h)); err != nil {
		return "", fmt.Errorf("gnark: writing %q: %w", path, err)
	}
	if err := buf.Flush(); err != nil {
		return "", fmt.Errorf("gnark: writing %q: %w", path, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// readFile opens path and reads it through a buffered stream. When wantSHA256
// is non-empty, every byte of path (including any trailing bytes) is hashed in
// the same pass and a mismatch is reported with the offending file path.
func readFile(path, wantSHA256 string, read func(io.Reader) error) (err error) {
	f, err := os.Open(path) //nolint:gosec // G703: caller-supplied asset path
	if err != nil {
		return fmt.Errorf("gnark: opening %q: %w", path, err)
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	buf := bufio.NewReaderSize(f, ioBufferSize)
	if wantSHA256 == "" {
		if err := read(buf); err != nil {
			return fmt.Errorf("gnark: reading %q: %w", path, err)
		}
		return nil
	}
	h := sha256.New()
	tr := io.TeeReader(buf, h)
	readErr := read(tr)
	if _, drainErr := io.Copy(io.Discard, tr); drainErr != nil {
		return fmt.Errorf("gnark: hashing %q: %w", path, drainErr)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != wantSHA256 {
		return fmt.Errorf("gnark: sha256 mismatch for %q: got %s, want %s", path, got, wantSHA256)
	}
	if readErr != nil {
		return fmt.Errorf("gnark: reading %q: %w", path, readErr)
	}
	return nil
}
