package recursion

import (
	"math/bits"
	"slices"
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/stretchr/testify/require"
)

// keyedProgram is publicProgram with muls more multiplications: programs of
// the same chips and columns, whose heights and setup values grow with muls.
// It is compiled size-oblivious, and proven.
func keyedProgram(t *testing.T, muls int) innerCase {
	t.Helper()
	m, addrs := publicProgram()
	y := addrs[2]
	for range muls {
		y = m.Mul(y, addrs[1])
	}
	m.Public(y, KindE6, "Z", 0)
	p, err := m.Compile(append(slices.Clone(testPCSOpts), compilers.ConfigurePCS(pcs.WithSizeOblivious()))...)
	require.NoError(t, err, "the program should compile size-oblivious")
	r, err := p.Execute(publicInputs())
	require.NoError(t, err)
	proof, pub := p.Prove(r)
	require.NoError(t, p.Verify(proof, pub), "the program's proof should verify natively")
	return innerCase{"keyed", p.Sys, proof, pub}
}

// keyHeights returns the log sizes of sys's modules, the values of a key's
// heights.
func keyHeights(sys *wiop.System) []Cell {
	res := make([]Cell, len(sys.Modules))
	for k, mod := range sys.Modules {
		res[k] = ScalarCell(field.NewElement(uint64(bits.TrailingZeros(uint(mod.Size())))))
	}
	return res
}

// keyedOuter is a machine verifying, under a key it takes as inputs (the
// root, then the heights), the proofs of the programs of sys's shape.
type keyedOuter struct {
	v *Verifier
	p *Program
}

func newKeyedOuter(t *testing.T, sys *wiop.System) keyedOuter {
	t.Helper()
	m := &Machine{}
	key := VerifierKey{Root: m.InputDigest()}
	for range sys.Modules {
		key.Heights = append(key.Heights, m.InputScalar())
	}
	v, err := NewVerifierUnder(m, sys, key)
	require.NoError(t, err, "the keyed verifier should build")
	p, err := m.Compile(testPCSOpts...)
	require.NoError(t, err, "the keyed verifier should compile")
	return keyedOuter{v, p}
}

// run verifies in the machine c's proof under the key (root, heights).
func (o keyedOuter) run(c innerCase, root field.Octuplet, heights []Cell) error {
	in, err := o.v.InputsOf(c.sys, c.proof, c.pub)
	if err != nil {
		return err
	}
	in = append(append([]Cell{Cell(root)}, heights...), in...)
	r, err := o.p.Execute(in)
	if err != nil {
		return err
	}
	return proveAndVerify(o.p, r)
}

// TestVerifierUnderKey: one verifier, built for a program and taking the key
// (setup commitment and heights) as cells, verifies the proofs of programs of
// the same chips at other heights and setup values, under their key only.
func TestVerifierUnderKey(t *testing.T) {
	small, large := keyedProgram(t, 1), keyedProgram(t, 300)
	require.NotEqual(t, keyHeights(small.sys), keyHeights(large.sys), "the programs' heights should differ")
	require.NotEqual(t, small.sys.PrecomputedCommitment, large.sys.PrecomputedCommitment, "the setups should differ")

	o := newKeyedOuter(t, small.sys)
	for _, c := range []innerCase{small, large} {
		require.NoError(t, o.run(c, c.sys.PrecomputedCommitment, keyHeights(c.sys)),
			"a proof of the %d-row program should verify under its key", c.sys.Modules[0].Size())
	}

	other := small
	t.Run("another root", func(t *testing.T) {
		require.Error(t, o.run(large, other.sys.PrecomputedCommitment, keyHeights(large.sys)))
	})
	t.Run("other heights", func(t *testing.T) {
		require.Error(t, o.run(large, large.sys.PrecomputedCommitment, keyHeights(other.sys)))
	})
	t.Run("one other height", func(t *testing.T) {
		for k := range large.sys.Modules {
			h := keyHeights(large.sys)
			one := field.One()
			h[k][0].Add(&h[k][0], &one)
			// a height off by one, out of the tables or not: rejected either way
			require.Error(t, o.run(large, large.sys.PrecomputedCommitment, h), "module %d", k)
		}
	})
}

// TestVerifierUnderKey_Rejects: the key must fit the system, and InputsOf
// takes the proofs of systems of the verifier's shape only.
func TestVerifierUnderKey_Rejects(t *testing.T) {
	small := keyedProgram(t, 1)
	m := &Machine{}
	_, err := NewVerifierUnder(m, small.sys, VerifierKey{Root: m.InputDigest(), Heights: []int{m.InputScalar()}})
	require.ErrorContains(t, err, "heights for the", "a height per module")

	static := machineInner(t)
	m = &Machine{}
	heights := make([]int, len(static.sys.Modules))
	for k := range heights {
		heights[k] = m.InputScalar()
	}
	_, err = NewVerifierUnder(m, static.sys, VerifierKey{Root: m.InputDigest(), Heights: heights})
	require.ErrorContains(t, err, "size-oblivious", "heights as cells need a size-oblivious opening")

	o := newKeyedOuter(t, small.sys)
	_, err = o.v.InputsOf(static.sys, static.proof, static.pub)
	require.Error(t, err, "a system of another shape")

	// without the key's heights, the heights are the system's
	m = &Machine{}
	v, err := NewVerifierUnder(m, small.sys, VerifierKey{Root: m.InputDigest()})
	require.NoError(t, err)
	large := keyedProgram(t, 300)
	_, err = v.InputsOf(large.sys, large.proof, large.pub)
	require.ErrorContains(t, err, "not the key's", "other heights")
}
