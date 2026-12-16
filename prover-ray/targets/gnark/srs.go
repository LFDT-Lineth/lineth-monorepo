package gnark

import (
	"errors"
	"fmt"
	"io"

	"github.com/consensys/gnark-crypto/ecc"
	bls12381 "github.com/consensys/gnark-crypto/ecc/bls12-381"
	"github.com/consensys/gnark-crypto/ecc/bls12-381/fr"
	"github.com/consensys/gnark-crypto/ecc/bls12-381/fr/fft"
	"github.com/consensys/gnark-crypto/ecc/bls12-381/kzg"
	"github.com/consensys/gnark-crypto/utils"
	"github.com/consensys/gnark/backend/plonk"
	"github.com/consensys/gnark/constraint"
)

// LoadSRS reads the canonical and Lagrange KZG SRS for ccs from two files in
// the gnark-crypto dump format ([kzg.SRS.WriteDump]). The canonical file may
// hold more points than ccs needs; only those are read. The Lagrange file
// must be of the exact size ccs needs, and is checked to be the Lagrange form
// of the canonical one (see [checkLagrange]). If lagrangePath is empty, the Lagrange
// SRS is computed from the canonical one instead.
//
// Choosing the production SRS is out of scope: the caller supplies the files.
func LoadSRS(ccs constraint.ConstraintSystem, canonicalPath, lagrangePath string) (*kzg.SRS, *kzg.SRS, error) {
	sizeCanonical, sizeLagrange := plonk.SRSSize(ccs)

	canonical := &kzg.SRS{}
	if err := readFile(canonicalPath, readDump(canonical, sizeCanonical)); err != nil {
		return nil, nil, err
	}
	if len(canonical.Pk.G1) < sizeCanonical {
		return nil, nil, fmt.Errorf("gnark: canonical SRS %q has %d points, want at least %d",
			canonicalPath, len(canonical.Pk.G1), sizeCanonical)
	}

	if lagrangePath == "" {
		lagrange, err := toLagrange(canonical, sizeLagrange)
		return canonical, lagrange, err
	}
	// The Lagrange SRS depends on the domain size, so it must be exactly sizeLagrange.
	lagrange := &kzg.SRS{}
	if err := readFile(lagrangePath, readDump(lagrange, sizeLagrange+1)); err != nil {
		return nil, nil, err
	}
	if n := len(lagrange.Pk.G1); n > sizeLagrange {
		return nil, nil, fmt.Errorf("gnark: Lagrange SRS %q has more than %d points",
			lagrangePath, sizeLagrange)
	} else if n < sizeLagrange {
		return nil, nil, fmt.Errorf("gnark: Lagrange SRS %q has %d points, want %d",
			lagrangePath, n, sizeLagrange)
	}
	if err := checkLagrange(canonical, lagrange); err != nil {
		return nil, nil, fmt.Errorf("gnark: Lagrange SRS %q: %w", lagrangePath, err)
	}
	return canonical, lagrange, nil
}

// checkLagrange checks that lagrange is the Lagrange form of the first
// len(lagrange) canonical points: it commits to a random polynomial both from
// its values, with lagrange, and from its coefficients, with canonical, and
// compares. Two SRS that differ anywhere fail it but with negligible
// probability, at the cost of two MSMs instead of recomputing the Lagrange
// form.
func checkLagrange(canonical, lagrange *kzg.SRS) error {
	n := len(lagrange.Pk.G1)
	v := make(fr.Vector, n)
	if err := v.SetRandom(); err != nil {
		return fmt.Errorf("sampling the check polynomial: %w", err)
	}
	var fromValues, fromCoeffs bls12381.G1Affine
	if _, err := fromValues.MultiExp(lagrange.Pk.G1, v, ecc.MultiExpConfig{}); err != nil {
		return err
	}
	// In place, v becomes the coefficients, in natural order: Lagrange point i
	// is the basis polynomial at ω^i.
	fft.NewDomain(uint64(n), fft.WithoutPrecompute()).FFTInverse(v, fft.DIF)
	utils.BitReverse(v)
	if _, err := fromCoeffs.MultiExp(canonical.Pk.G1[:n], v, ecc.MultiExpConfig{}); err != nil {
		return err
	}
	if !fromValues.Equal(&fromCoeffs) {
		return errors.New("not the Lagrange form of the canonical SRS")
	}
	return nil
}

// toLagrange returns the Lagrange form of the first size points of the
// canonical SRS. PLONK setup only reads its proving-key points.
func toLagrange(canonical *kzg.SRS, size int) (*kzg.SRS, error) {
	g1, err := kzg.ToLagrangeG1(canonical.Pk.G1[:size])
	if err != nil {
		return nil, fmt.Errorf("gnark: computing the Lagrange SRS: %w", err)
	}
	lagrange := &kzg.SRS{}
	lagrange.Pk.G1 = g1
	return lagrange, nil
}

// readDump returns the decoder of a dumped SRS, reading at most maxPoints
// proving-key points if given.
func readDump(into *kzg.SRS, maxPoints ...int) func(io.Reader) error {
	return func(r io.Reader) error {
		return into.ReadDump(r, maxPoints...)
	}
}
