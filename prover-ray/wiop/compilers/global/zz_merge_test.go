package global_test

import (
	"testing"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/global"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/stretchr/testify/require"
)

// TestZZMergedBuckets: three buckets (ratios 1, 2, 4) on three columns; the
// merged quotient accepts the honest witness and rejects a wrong row in any
// one bucket's column alone.
func TestZZMergedBuckets(t *testing.T) {
	if !global.MergeBuckets {
		t.Skip("GLOBAL_MERGE_BUCKETS unset")
	}
	const size = 16
	build := func() (*wiop.System, [3]*wiop.Column) {
		sys := wiop.NewSystemf("gl-merged")
		r0 := sys.NewRound()
		mod := sys.NewSizedModule(sys.Context.Childf("mod"), size, wiop.PaddingDirectionNone)
		var cols [3]*wiop.Column
		for i := range cols {
			cols[i] = mod.NewColumn(sys.Context.Childf("col%d", i), r0)
		}
		one := wiop.NewConstantField(field.One())
		step := func(c *wiop.Column) wiop.Expression {
			return wiop.Sub(wiop.Sub(c.View(), c.View().Shift(-1)), one)
		}
		sq := func(c *wiop.Column) wiop.Expression { return wiop.Mul(c.View(), c.View()) }
		mod.NewVanishing(sys.Context.Childf("r1"), step(cols[0]))
		mod.NewVanishing(sys.Context.Childf("r2"), wiop.Mul(step(cols[1]), sq(cols[1])))
		mod.NewVanishing(sys.Context.Childf("r4"), wiop.Mul(step(cols[2]), wiop.Mul(sq(cols[2]), sq(cols[2]))))
		global.Compile(sys)
		pcs.Compile(sys)
		return sys, cols
	}
	vec := func(bad bool) *wiop.ConcreteVector {
		v := colVec(size, 0, 0)
		e := v.Plain.AsBase()
		for i := range e {
			e[i].SetUint64(uint64(i + 1))
		}
		if bad {
			e[5].SetUint64(99)
		}
		return v
	}
	for badCol := -1; badCol < 3; badCol++ {
		sys, cols := build()
		proof, pub := sys.Prove(func(rt *wiop.Runtime) {
			for i, c := range cols {
				rt.AssignColumn(c, vec(i == badCol))
			}
		})
		if badCol < 0 {
			require.NoError(t, sys.Verify(proof, pub), "honest witness must verify")
			nShares := 0
			for _, r := range sys.Rounds {
				for _, c := range r.Columns {
					if c.IsExtension {
						nShares++
					}
				}
			}
			require.Equal(t, 4, nShares, "one set of maxRatio shares")
		} else {
			require.Error(t, sys.Verify(proof, pub), "a wrong row in bucket column %d must be rejected", badCol)
		}
	}
}
