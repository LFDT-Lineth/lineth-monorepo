package polynomials

import (
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/std/math/emulated"
	"github.com/consensys/linea-monorepo/prover/maths/field/fext"
	"github.com/consensys/linea-monorepo/prover/maths/field/koalagnark"
)

func eval(poly []fext.Element, x fext.Element) fext.Element {
	var res fext.Element
	s := len(poly)
	for i := 0; i < len(poly); i++ {
		res.Mul(&res, &x)
		res.Add(&res, &poly[s-1-i])
	}
	return res
}

// GnarkEvalCanonical evaluates p at z where p represents the polnyomial ∑ᵢp[i]Xⁱ
func GnarkEvalCanonical(api frontend.API, p []koalagnark.Element, z koalagnark.Ext) koalagnark.Ext {
	f := koalagnark.NewAPI(api)

	res := f.ZeroExt()
	s := len(p)
	for i := 0; i < len(p); i++ {
		res = f.MulExt(res, z)
		res = f.AddByBaseExt(res, p[s-1-i])
	}
	return res
}

// GnarkEvalCanonicalExt evaluates p at z where p represents the polnyomial ∑ᵢp[i]Xⁱ
func GnarkEvalCanonicalExt(api frontend.API, p []koalagnark.Ext, z koalagnark.Ext) koalagnark.Ext {
	f := koalagnark.NewAPI(api)

	res := f.ZeroExt()
	s := len(p)
	for i := 0; i < len(p); i++ {
		res = f.MulExt(res, z)
		res = f.AddExt(res, p[s-1-i])
	}
	return res
}

// GnarkEvalCanonicalBatch evaluates multiple different polynomials (polys) at the same point z.
// This is more efficient than calling GnarkEvalCanonical multiple times when evaluating
// different polynomials at the same point.
//
// Uses a shared computation of powers of z to avoid redundant multiplications.
// For k polynomials each of degree d, this saves approximately (k-1)*d MulExt operations
// by computing z, z², z³, ... only once and reusing them.
//
// Algorithm:
//  1. Find the maximum degree among all polynomials
//  2. Precompute powers: z⁰, z¹, z², ..., z^maxDegree (computed once)
//  3. For each polynomial, use the precomputed powers to evaluate via direct summation
//
// Cost comparison (for k polynomials of degree d):
//   - Individual calls: k * d MulExt operations (Horner's method)
//   - Batch: d MulExt (powers) ≈ MUCH LESS MulExt count
func GnarkEvalCanonicalBatch(api frontend.API, polys [][]koalagnark.Element, z koalagnark.Ext) []koalagnark.Ext {
	if len(polys) == 0 {
		return nil
	}
	if len(polys) == 1 {
		return []koalagnark.Ext{GnarkEvalCanonical(api, polys[0], z)}
	}

	f := koalagnark.NewAPI(api)

	// Find maximum polynomial degree to determine how many powers we need
	maxDegree := 0
	for _, poly := range polys {
		if len(poly) > maxDegree {
			maxDegree = len(poly)
		}
	}

	if maxDegree == 0 {
		results := make([]koalagnark.Ext, len(polys))
		zero := f.ZeroExt()
		for i := range results {
			results[i] = zero
		}
		return results
	}

	if !f.IsNative() {
		return gnarkEvalCanonicalBatchEmulated(api, f, polys, z, maxDegree)
	}

	// Precompute powers of z: [z⁰, z¹, z², ..., z^(maxDegree-1)]
	// This is computed once and shared across all polynomial evaluations
	powers := make([]koalagnark.Ext, maxDegree)
	powers[0] = f.OneExt()
	for i := 1; i < maxDegree; i++ {
		powers[i] = f.MulExt(powers[i-1], z)
	}

	// Evaluate each polynomial using the precomputed powers
	// For polynomial p(x) = ∑ᵢ p[i]·xⁱ, compute ∑ᵢ p[i]·powers[i]
	results := make([]koalagnark.Ext, len(polys))

	for j, poly := range polys {
		if len(poly) == 0 {
			results[j] = f.ZeroExt()
			continue
		}
		terms := make([]koalagnark.Ext, len(poly))
		for i := range poly {
			terms[i] = f.MulByFpExt(powers[i], poly[i])
		}
		results[j] = f.SumExt(terms...)
	}

	return results
}

// gnarkEvalCanonicalBatchEmulated is the emulated-field (e.g. BLS12-377 outer
// circuit) version of [GnarkEvalCanonicalBatch]. The powers of z are computed
// and fully reduced once; then every output coordinate of every polynomial is
// computed as a single fused dot product
//
//	res[j][k] = ∑ᵢ polys[j][i] · powers[i][k]
//
// using unreduced products, summed and reduced once (one emulated
// multiplication check per coordinate instead of one per term).
func gnarkEvalCanonicalBatchEmulated(
	api frontend.API, f *koalagnark.API, polys [][]koalagnark.Element, z koalagnark.Ext, maxDegree int,
) []koalagnark.Ext {
	e, err := emulated.NewField[emulated.KoalaBear](api) // cached per circuit
	if err != nil {
		panic(err)
	}

	// Reduced powers: reduced operands keep the fused products narrow.
	powers := make([]koalagnark.Ext, maxDegree)
	powers[0] = f.OneExt()
	for i := 1; i < maxDegree; i++ {
		powers[i] = f.ModReduceExt(f.MulExt(powers[i-1], z))
	}
	pc := make([][4]*emulated.Element[emulated.KoalaBear], maxDegree)
	for i := range powers {
		pc[i] = [4]*emulated.Element[emulated.KoalaBear]{
			&powers[i].B0.A0.EV, &powers[i].B0.A1.EV, &powers[i].B1.A0.EV, &powers[i].B1.A1.EV,
		}
	}

	results := make([]koalagnark.Ext, len(polys))
	for j, poly := range polys {
		if len(poly) == 0 {
			results[j] = f.ZeroExt()
			continue
		}
		var out [4]koalagnark.Element
		terms := make([]*emulated.Element[emulated.KoalaBear], len(poly))
		for k := 0; k < 4; k++ {
			for i := range poly {
				terms[i] = e.MulNoReduce(&poly[i].EV, pc[i][k])
			}
			out[k] = koalagnark.Element{EV: *e.Reduce(e.Sum(terms...))}
		}
		results[j] = koalagnark.Ext{
			B0: koalagnark.E2{A0: out[0], A1: out[1]},
			B1: koalagnark.E2{A0: out[2], A1: out[3]},
		}
	}
	return results
}
