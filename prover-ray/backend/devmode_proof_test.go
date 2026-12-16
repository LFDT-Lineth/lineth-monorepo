package backend

import (
	"bytes"
	"testing"

	bls12381 "github.com/consensys/gnark-crypto/ecc/bls12-381"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// solidityPLONKProofSize is the size of a BLS12-381 PLONK proof with one BSB22
// commitment in the layout the gnark Solidity verifier reads: 96-byte
// uncompressed G1 points and 32-byte claimed values. The commitment comes
// from the range checks of the public-input reduction mod the BN254 order
// (wiop/gnark_wrapper_bn254_reduction.go): 1056 bytes without it, plus its
// 32-byte claimed value and its 96-byte point.
const solidityPLONKProofSize = 1184

// solidityG1Size is the size of an uncompressed BLS12-381 G1 point.
const solidityG1Size = 96

// solidityPLONKProofPoints are the offsets of the G1 points in that layout:
// L, R, O, H0, H1, H2, Z, the two opening proofs, and the BSB22 commitment
// (after its claimed value).
var solidityPLONKProofPoints = []int{0, 96, 192, 288, 384, 480, 736, 864, 960, 1088}

func TestDevmodeProof(t *testing.T) {
	hash := bytes.Repeat([]byte{0xab}, guestOutputHashSize)
	pub := executedPublicInputs(hash)

	t.Run("aggregation is a gnark PLONK proof", func(t *testing.T) {
		got, err := devmodeProof(ProofTypeRollupAggregation, pub)
		require.NoError(t, err)
		require.Len(t, got, solidityPLONKProofSize, "the proof should have the Solidity layout")
		for _, off := range solidityPLONKProofPoints {
			var p bls12381.G1Affine
			_, err := p.SetBytes(got[off : off+solidityG1Size])
			assert.NoError(t, err, "the bytes at %d should be a G1 point", off)
		}
	})

	for _, typ := range []ProofType{ProofTypeL2Execution, ProofTypeRollup} {
		t.Run(string(typ)+" is a wiop devmode image", func(t *testing.T) {
			got, err := devmodeProof(typ, pub)
			require.NoError(t, err)
			assert.Equal(t, devmodeImage(t, hash), got)
		})
	}
}
