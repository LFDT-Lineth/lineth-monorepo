package conglomeration

import (
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/fri"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
)

// The default FRI parameters of the root proof checked by the gnark BN254
// PLONK wrapper (#4678): the root's Reed-Solomon blowup and its FRI query
// count. A low blowup keeps the root proof fast, and the queries it needs for
// the same security grow the wrapper, which must stay within gnark's PLONK
// proving limit of 2^26 constraints. Measured on an arity-1 root over
// internal nodes at the default parameters, with the BN-packed Merkle path
// checks of the wrapper: 8/77 proves the root in 27s and gives a wrapper of
// 56.1M constraints; 16/58 proves it in 45s for 50.2M; 64/39 in 2m42s for
// 44.4M.
const (
	DefaultGnarkRootRSBlowup      = 8
	DefaultGnarkRootFRINumQueries = 77
)

// GnarkRootOptions returns the compiler options of a root program whose proof
// is verified by the gnark BN254 wrapper: the BN-packed Merkle hash, the
// Reed-Solomon blowup and the FRI query count, for [RecursionMerger.NewRoot].
// Use [DefaultGnarkRootRSBlowup] and [DefaultGnarkRootFRINumQueries] unless
// another trade-off between the root's proving time and the wrapper's size is
// wanted; the pair sets the root proof's security level.
func GnarkRootOptions(rsBlowup, numQueries int) []compilers.Option {
	return []compilers.Option{compilers.ConfigurePCS(
		pcs.WithMerkleHash(fri.MerkleHashBNPacked),
		pcs.WithRSBlowup(rsBlowup),
		pcs.WithFRINumQueries(numQueries),
	)}
}
