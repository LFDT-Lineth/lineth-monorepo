package gnark

import (
	"fmt"
	"io"

	"github.com/consensys/gnark-crypto/ecc/bn254/kzg"
	"github.com/consensys/gnark/backend/plonk"
	"github.com/consensys/gnark/constraint"
)

// LoadSRS reads the canonical and Lagrange KZG SRS for ccs from two files in
// the gnark-crypto dump format ([kzg.SRS.WriteDump]). The canonical file may
// hold more points than ccs needs; only those are read. The Lagrange file
// must be of the exact size ccs needs. If lagrangePath is empty, the Lagrange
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
	lagrange := &kzg.SRS{}
	if err := readFile(lagrangePath, readDump(lagrange)); err != nil {
		return nil, nil, err
	}
	if len(lagrange.Pk.G1) != sizeLagrange {
		return nil, nil, fmt.Errorf("gnark: Lagrange SRS %q has %d points, want %d",
			lagrangePath, len(lagrange.Pk.G1), sizeLagrange)
	}
	return canonical, lagrange, nil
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
