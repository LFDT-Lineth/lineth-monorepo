package poseidon2

// THROWAWAY (benchmarking only, do not commit).

import (
	"testing"

	kbcircuit "github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/circuit"
	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/scs"
	"github.com/stretchr/testify/require"
)

type benchChainCircuit struct {
	A, B [8]kbcircuit.Element
	N    int `gnark:"-"`
}

func (c *benchChainCircuit) Define(api frontend.API) error {
	h := NewKoalagnarkMDHasher(api)
	a := c.A
	for range c.N {
		a = h.compressPoseidon2(a, c.B)
	}
	k := kbcircuit.NewAPI(api)
	for i := range 8 {
		k.AssertIsEqual(a[i], a[i])
	}
	return nil
}

func TestBenchCompressConstraints(t *testing.T) {
	for _, n := range []int{1, 100} {
		ccs, err := frontend.Compile(ecc.BN254.ScalarField(), scs.NewBuilder, &benchChainCircuit{N: n})
		require.NoError(t, err)
		t.Logf("compressions=%d constraints=%d per-compression=%d", n, ccs.GetNbConstraints(), ccs.GetNbConstraints()/n)
	}
}
