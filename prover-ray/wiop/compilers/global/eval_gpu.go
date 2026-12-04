//go:build gpu

package global

import (
	"fmt"
	"math/bits"
	"sync"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/gpu"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/parallel"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/sirupsen/logrus"
)

// gpuEval is [EvalProverAction.Run] with the LagrangeEval queries evaluated
// on the device: from the committed plaintext of the columns committed to the
// device (the column written down to its full size, so padding needs no
// special case), the other columns written down and uploaded. The queries the
// device cannot evaluate run on the CPU at the same time.
// Each claim is scale·Σ_j w_j·C[j] with w_j = ω^j/(z' − ω^j) and
// scale = (z'^n − 1)/n, as wiop's evalPolynomialsShared computes it.
func gpuEval(les []*wiop.LagrangeEval, rt *wiop.Runtime) {
	start := time.Now()
	var onGPU, onCPU []*wiop.LagrangeEval
	for _, le := range les {
		if gpuEvaluable(le, rt) {
			onGPU = append(onGPU, le)
		} else {
			onCPU = append(onCPU, le)
		}
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		cost := make([]int, len(onCPU))
		for i, le := range onCPU {
			cost[i] = len(le.Polynomials) * le.Polynomials[0].Column.Module.RuntimeSize(rt)
		}
		parallel.ExecuteLargestFirst(cost, func(i, _ int) { onCPU[i].SelfAssign(rt) })
	})
	for _, le := range onGPU {
		evalOnDevice(le, rt)
	}
	wg.Wait()
	if gpuCheck {
		for _, le := range onGPU {
			if err := le.Check(rt); err != nil {
				panic(fmt.Sprintf("global: GPU LagrangeEval differs from the CPU: %v", err))
			}
		}
	}
	if gpuTiming {
		logrus.Infof("[gpu eval] %d queries on the device, %d on the CPU: %v", len(onGPU), len(onCPU), time.Since(start))
	}
}

// evalDomain is the size and point of the CPU's lagrangeDomain.
type evalDomain struct {
	n int
	z field.Ext
}

// evalTerm returns the domain of the CPU's evalPolynomialsShared for pv.
func evalTerm(pv *wiop.ColumnView, rt *wiop.Runtime, z field.Ext) evalDomain {
	cv := rt.PeekColumnAssignment(pv.Column)
	m := pv.Column.Module
	d := evalDomain{n: cv.Plain.Len(), z: z}
	if m.Padding != wiop.PaddingDirectionNone {
		d.n = m.RuntimeSize(rt)
	}
	if k := pv.ShiftingOffset; k != 0 {
		var omegaK field.Element
		omegaK.ExpInt64(field.RootOfUnityBy(m.RuntimeSize(rt)), int64(k))
		d.z.MulByElement(&d.z, &omegaK)
	}
	return d
}

func gpuEvaluable(le *wiop.LagrangeEval, rt *wiop.Runtime) bool {
	p := le.EvaluationPoint.EvaluateSingle(rt).Value
	if p.IsBase() {
		return false
	}
	for _, pv := range le.Polynomials {
		d := evalTerm(pv, rt, p.AsExt())
		if d.n == 0 || d.n&(d.n-1) != 0 {
			return false
		}
		if _, ok := committedOnDevice(pv.Column, rt, d.n); ok {
			continue
		}
		// Uploaded (a precomputed table column, say): read on the host.
		if cv := rt.PeekColumnAssignment(pv.Column); !cv.HostReady() || (!pv.Column.IsExtension && !cv.Plain.IsBase()) {
			return false
		}
	}
	return true
}

func evalOnDevice(le *wiop.LagrangeEval, rt *wiop.Runtime) {
	z := le.EvaluationPoint.EvaluateSingle(rt).Value.AsExt()
	type group struct {
		d     evalDomain
		terms []int
	}
	var groups []group
	idx := map[evalDomain]int{}
	for i, pv := range le.Polynomials {
		d := evalTerm(pv, rt, z)
		g, ok := idx[d]
		if !ok {
			g = len(groups)
			idx[d] = g
			groups = append(groups, group{d: d})
		}
		groups[g].terms = append(groups[g].terms, i)
	}
	results := make([]field.Ext, len(le.Polynomials))
	for _, g := range groups {
		n := g.d.n
		w := gpu.Alloc(6 * n)
		gpu.LagrangeWeights(w, n, field.RootOfUnityBy(n), g.d.z)
		cols := make([]gpu.Buf, len(g.terms))
		isExt := make([]bool, len(g.terms))
		var uploaded []gpu.Buf
		for i, t := range g.terms {
			col := le.Polynomials[t].Column
			isExt[i] = col.IsExtension
			if buf, ok := committedOnDevice(col, rt, n); ok {
				cols[i] = buf
				continue
			}
			cv := rt.GetColumnAssignment(col)
			if col.IsExtension {
				host := make([]field.Ext, n)
				writeColumnExt(cv, col.Module.Padding, host)
				cols[i] = gpu.Alloc(6 * n)
				cols[i].UploadExts(host)
			} else {
				host := make([]field.Element, n)
				writeColumnBase(cv, col.Module.Padding, host)
				cols[i] = gpu.Alloc(n)
				cols[i].UploadElements(host)
			}
			uploaded = append(uploaded, cols[i])
		}
		sums := gpu.InnerProducts(cols, isExt, w, n)
		w.Free()
		for _, b := range uploaded {
			b.Free()
		}
		// (z'^n − 1)/n
		var one field.Ext
		one.SetOne()
		scale := g.d.z
		for range bits.TrailingZeros(uint(n)) {
			scale.Square(&scale)
		}
		scale.Sub(&scale, &one)
		var invN field.Element
		invN.SetUint64(uint64(n))
		invN.Inverse(&invN)
		scale.MulByElement(&scale, &invN)
		for i, t := range g.terms {
			results[t].Mul(&sums[i], &scale)
		}
	}
	for i, claim := range le.EvaluationClaims {
		rt.AssignCell(claim, field.ElemFromExt(results[i]))
	}
}

// committedOnDevice returns the committed plaintext of col, n rows, when its
// round was committed to the device.
func committedOnDevice(col *wiop.Column, rt *wiop.Runtime, n int) (gpu.Buf, bool) {
	dcol, ok := pcs.DeviceColumn(rt, col)
	if !ok || 1<<dcol.SizeLog2 != n || dcol.IsExt != col.IsExtension {
		return gpu.Buf{}, false
	}
	return gpu.CommittedPlaintext(dcol)
}
