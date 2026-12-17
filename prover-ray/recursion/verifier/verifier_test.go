package verifier_test

import (
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/recursion/verifier"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/stretchr/testify/require"
)

// TestNew_Misuse: New, Define and Assign reject what they cannot verify.
func TestNew_Misuse(t *testing.T) {
	_, err := verifier.New(nil)
	require.Error(t, err, "no system")

	m := &recursion.Machine{}
	m.Public(m.InputScalar(), recursion.KindScalar, "S", 0)
	p, err := m.Compile(compilers.ConfigurePCS(pcs.WithSizeOblivious(), pcs.WithFRINumQueries(2)))
	require.NoError(t, err)

	v, err := verifier.New(p.Sys)
	require.NoError(t, err)
	_, err = v.Assign(p.Sys, wiop.Proof{}, nil)
	require.ErrorContains(t, err, "before Define")

	outer := &recursion.Machine{}
	_, err = v.Define(outer, verifier.Key{Root: outer.InputDigest(), Heights: []int{outer.InputScalar()}})
	require.ErrorContains(t, err, "heights for the", "a height per module")

	heights := make([]int, len(p.Sys.Modules))
	for k := range heights {
		heights[k] = outer.InputScalar()
	}
	pubs, err := v.Define(outer, verifier.Key{Root: outer.InputDigest(), Heights: heights})
	require.NoError(t, err)
	require.Len(t, pubs, len(p.Sys.PublicInputs), "the child's public inputs")
	_, err = v.Define(outer, verifier.Key{Root: outer.InputDigest()})
	require.ErrorContains(t, err, "with heights and one without")
}
