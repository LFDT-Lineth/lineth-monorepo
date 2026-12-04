//go:build gpu

package global

import (
	"fmt"
	"math/bits"
	"os"
	"slices"
	"sync"
	"time"
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/gpu"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/hugepage"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/compilers/pcs"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/internal/vecprog"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop/internal/vecprog/gpuprog"
	gutils "github.com/consensys/gnark-crypto/utils"
	"github.com/sirupsen/logrus"
)

// The GPU quotient: the computation of [moduleQuotient.run] on the device,
// with the same results bit for bit. PROVER_ACCEL=gpu turns it on;
// PROVER_ACCEL_CHECK=1 also runs the CPU code on every module and panics on
// a difference; PROVER_ACCEL_TIMING=1 logs the time of every module.
var (
	gpuCheck  bool
	gpuTiming bool
)

func init() {
	if os.Getenv("PROVER_ACCEL") == "gpu" {
		quotientAccel = gpuQuotient
		quotientAccelFlush = flushShares
		evalAccel = gpuEval
		gpuCheck = os.Getenv("PROVER_ACCEL_CHECK") != ""
		gpuTiming = os.Getenv("PROVER_ACCEL_TIMING") != ""
	}
}

// Device tables depending only on sizes and shifts, kept for the process.
var (
	tablesMu sync.Mutex
	tables   = map[string]gpu.Buf{}
)

func deviceTable(key string, build func() []field.Element) gpu.Buf {
	tablesMu.Lock()
	defer tablesMu.Unlock()
	if b, ok := tables[key]; ok {
		return b
	}
	v := build()
	b := gpu.Alloc(len(v))
	b.UploadElements(v)
	tables[key] = b
	return b
}

// powersTable is (scale·s^i), i < n, bit-reversed when brev.
func powersTable(n int, s, scale field.Element, brev bool) []field.Element {
	t := make([]field.Element, n)
	t[0] = scale
	for i := 1; i < n; i++ {
		t[i].Mul(&t[i-1], &s)
	}
	if brev {
		gutils.BitReverse(t)
	}
	return t
}

func invOf(n int) field.Element {
	var v field.Element
	v.SetUint64(uint64(n))
	v.Inverse(&v)
	return v
}

// cosetEvalTable scales bit-reversed (n·)coefficients into coset k of
// cosetShifts(n, R): (1/n)·s_k^bitrev(r).
func cosetEvalTable(n, R, k int) gpu.Buf {
	return deviceTable(fmt.Sprintf("eval/%d/%d/%d", n, R, k), func() []field.Element {
		return powersTable(n, cosetShifts(n, R)[k], invOf(n), true)
	})
}

// cosetInterpTable turns the unscaled inverse NTT of values on coset k of
// cosetShifts(n, ratio) into the coefficients: (1/n)·s_k^-bitrev(r).
func cosetInterpTable(n, ratio, k int) gpu.Buf {
	return deviceTable(fmt.Sprintf("interp/%d/%d/%d", n, ratio, k), func() []field.Element {
		var sInv field.Element
		sInv.Inverse(&cosetShifts(n, ratio)[k])
		return powersTable(n, sInv, invOf(n), true)
	})
}

// rootPowers is ω_n^i, i < n, with the quotient's root of unity.
func rootPowers(n int) gpu.Buf {
	return deviceTable(fmt.Sprintf("pw/%d", n), func() []field.Element {
		var one field.Element
		one.SetOne()
		return powersTable(n, field.RootOfUnityBy(n), one, false)
	})
}

func shiftsTable(n, R int) gpu.Buf {
	return deviceTable(fmt.Sprintf("shifts/%d/%d", n, R), func() []field.Element { return cosetShifts(n, R) })
}

func uploadSmall(v []field.Element) gpu.Buf {
	b := gpu.Alloc(len(v))
	b.UploadElements(v)
	return b
}

// gpuQuotient is [moduleQuotient.run] on the device.
func gpuQuotient(q *moduleQuotient, rt *wiop.Runtime, sink shareSink) {
	start := time.Now()
	if !gpuCheck {
		q.runGPU(rt, sink)
	} else {
		got := map[*wiop.Column][]field.Ext{}
		q.runGPU(rt, func(col *wiop.Column, share []field.Ext) { got[col] = share })
		flushShares()
		n := 0
		q.run(rt, func(col *wiop.Column, share []field.Ext) {
			if !slices.Equal(got[col], share) {
				panic(fmt.Sprintf("global: GPU quotient: share %q of module %q differs from the CPU's", col.Context.Path(), q.m.Context.Path()))
			}
			n++
			sink(col, got[col])
		})
		if n != len(got) {
			panic(fmt.Sprintf("global: GPU quotient: %d shares, the CPU has %d", len(got), n))
		}
	}
	if gpuTiming {
		logrus.Infof("[gpu quotient] module %s: n %d, R %d, %d columns, %v", q.m.Context.Path(), q.m.RuntimeSize(rt), q.maxRatio, len(q.rootCols), time.Since(start))
	}
}

func (q *moduleQuotient) runGPU(rt *wiop.Runtime, sink shareSink) {
	n := q.m.RuntimeSize(rt)
	if !q.m.IsDynamic() && n != q.m.Size() {
		panic(fmt.Sprintf("wiop/compilers: global quotient prover action called with runtime size %d but module size is %d", n, q.m.Size()))
	}
	logn := bits.Len(uint(n)) - 1
	R := q.maxRatio
	nR := n * R
	coinExt := rt.GetCoinValue(q.mergeCoin).Ext

	// --- Columns on the R cosets: one plane per base column, six per
	// extension column, each holding the R cosets of n values. The planes are
	// sorted by coset step, so that the planes coset k needs are a prefix. ---
	order := make([]int, len(q.rootCols))
	for i := range order {
		order[i] = i
	}
	step := func(c int) int { return R / q.colRatios[c] }
	slices.SortStableFunc(order, func(a, b int) int { return step(a) - step(b) })
	planeOf := make([]int, len(q.rootCols))
	planes := 0
	for _, c := range order {
		planeOf[c] = planes
		planes++
		if q.rootCols[c].IsExtension {
			planes += 5
		}
	}
	T := gpu.Alloc(planes * nR)
	defer T.Free()
	stage := gpu.Alloc(6 * n)
	defer stage.Free()
	hostBase := make([]field.Element, n)
	hostExt := make([]field.Ext, 0)
	for c, col := range q.rootCols {
		cv := rt.GetColumnAssignment(col)
		dst := T.At(planeOf[c] * nR)
		// A column committed to the device is read there, written down to
		// n rows by the commit, as writeColumn* do.
		if dcol, ok := pcs.DeviceColumn(rt, col); ok && 1<<dcol.SizeLog2 == n {
			if src, ok := gpu.CommittedPlaintext(dcol); ok {
				if col.IsExtension {
					gpu.AoSToPlanar(src, dst, nR, n)
				} else {
					gpu.Copy(dst, src, n)
				}
				continue
			}
		}
		if col.IsExtension {
			if hostExt == nil || len(hostExt) < n {
				hostExt = make([]field.Ext, n)
			}
			writeColumnExt(cv, q.m.Padding, hostExt[:n])
			stage.UploadExts(hostExt[:n])
			gpu.AoSToPlanar(stage, dst, nR, n)
			continue
		}
		if !cv.Plain.IsBase() {
			panic(fmt.Sprintf("wiop/compilers: global quotient does not support extension-field data in base column %q", col.Context.Path()))
		}
		writeColumnBase(cv, q.m.Padding, hostBase)
		dst.UploadElements(hostBase)
	}
	gpu.INTT(T, nR, planes, logn)
	for k := R - 1; k >= 0; k-- {
		// planes whose coset step divides k: a prefix
		P := 0
		for _, c := range order {
			if k%step(c) != 0 {
				break
			}
			P = planeOf[c] + 1
			if q.rootCols[c].IsExtension {
				P += 5
			}
		}
		if P == 0 {
			continue
		}
		gpu.MulTable(T.At(k*n), T, nR, P, n, cosetEvalTable(n, R, k))
		gpu.NTT(T.At(k*n), nR, P, logn)
	}

	// Leaves: placeholder host tables, each standing for a device table.
	leafBase := map[*field.Element]gpu.Leaf{}
	leafExt := map[*field.Ext]gpu.Leaf{}
	colTok := map[wiop.ObjectID]int{} // column -> index in toks
	var toksBase [][]field.Element
	var toksExt [][]field.Ext
	for c, col := range q.rootCols {
		lf := gpu.Leaf{Table: T.At(planeOf[c] * nR), PlaneStride: nR}
		if col.IsExtension {
			tok := make([]field.Ext, 1)
			leafExt[&tok[0]] = lf
			colTok[col.Context.ID] = len(toksExt)
			toksExt = append(toksExt, tok)
		} else {
			tok := make([]field.Element, 1)
			leafBase[&tok[0]] = lf
			colTok[col.Context.ID] = len(toksBase)
			toksBase = append(toksBase, tok)
		}
	}

	// Lagrange selectors and cancellations, on the device.
	var owned []gpu.Buf
	defer func() {
		for i := range owned {
			owned[i].Free()
		}
	}()
	selTok := map[int][]field.Element{}
	for i := range q.buckets {
		for _, v := range bktVanishings(&q.buckets[i]) {
			pos := map[int]struct{}{}
			collectLagrangeSelectorPositions(v.Expression, pos)
			for p := range pos {
				if _, ok := selTok[p]; ok {
					continue
				}
				pp := ((p % n) + n) % n
				var omegaP, numCoef, one field.Element
				omegaP.ExpInt64(field.RootOfUnityBy(n), int64(pp))
				numCoef.Mul(&omegaP, ptr(invOf(n)))
				one.SetOne()
				num := make([]field.Element, R)
				for k, s := range cosetShifts(n, R) {
					num[k].ExpInt64(s, int64(n))
					num[k].Sub(&num[k], &one)
					num[k].Mul(&num[k], &numCoef)
				}
				numBuf := uploadSmall(num)
				out := gpu.Alloc(nR)
				gpu.Selector(out, n, R, shiftsTable(n, R), rootPowers(n), numBuf, omegaP)
				owned = append(owned, numBuf, out)
				tok := make([]field.Element, 1)
				leafBase[&tok[0]] = gpu.Leaf{Table: out}
				selTok[p] = tok
			}
		}
	}
	cancelTok := map[string][]field.Element{}
	cancelBuf := map[*field.Element]gpu.Buf{}
	cancellation := func(cancelled []int) []field.Element {
		if len(cancelled) == 0 {
			return nil
		}
		key := fmt.Sprint(cancelled)
		if tok, ok := cancelTok[key]; ok {
			return tok
		}
		omega := field.RootOfUnityBy(n)
		roots := make([]field.Element, len(cancelled)+1)
		for i, pos := range cancelled {
			if pos < 0 {
				pos += n
			}
			roots[i].ExpInt64(omega, int64(pos))
		}
		roots[len(cancelled)].SetOne()
		rootsBuf := uploadSmall(roots)
		out := gpu.Alloc(nR)
		gpu.Cancellation(out, n, R, shiftsTable(n, R), rootPowers(n), rootsBuf, len(cancelled))
		owned = append(owned, rootsBuf, out)
		tok := make([]field.Element, 1)
		cancelTok[key] = tok
		cancelBuf[&tok[0]] = out
		return tok
	}

	// --- Buckets ---
	var coinPow field.Ext
	coinPow.SetOne()
	type deviceShares struct {
		buf   gpu.Buf
		ratio int
	}
	var mergedShares []deviceShares
	for bi := range q.buckets {
		bkt := &q.buckets[bi]
		ratio := bkt.ratio
		N := n * ratio
		if q.merged == nil {
			coinPow.SetOne()
		}
		annInv := bkt.annInv
		if annInv == nil {
			annInv = annihilatorInverses(n, ratio)
		}

		b := vecprog.NewBuilder()
		leaf := func(expr wiop.Expression) int {
			switch e := expr.(type) {
			case *wiop.ColumnView:
				offset := ((e.ShiftingOffset % n) + n) % n
				if e.Column.IsExtension {
					return b.Ext(toksExt[colTok[e.Column.Context.ID]], offset)
				}
				return b.Base(toksBase[colTok[e.Column.Context.ID]], offset)
			case *wiop.LagrangeSelector:
				return b.Base(selTok[e.Position], 0)
			}
			panic(fmt.Sprintf("wiop/compilers: unsupported expression type %T in the quotient", expr))
		}
		lowering := wiop.NewExpressionLowering(rt, b, leaf)
		for _, v := range bktVanishings(bkt) {
			b.Accumulate(lowering.Lower(v.Expression), cancellation(v.CancelledPositions), coinPow)
			coinPow.Mul(&coinPow, &coinExt)
		}
		ex := b.Compile(n, ratio, R/ratio).Export()
		prog := gpuprog.Encode(&ex, gpuprog.Resolver{
			Leaf: func(nd *vecprog.ExportNode) gpu.Leaf {
				if nd.Padded {
					panic("global: GPU quotient: padded leaves are not supported")
				}
				lf, ok := leafExt[unsafe.SliceData(nd.TableExt)]
				if nd.Kind == vecprog.NodeVecBase {
					lf, ok = leafBase[unsafe.SliceData(nd.TableBase)]
				}
				if !ok {
					panic("global: GPU quotient: a leaf has no device table")
				}
				return lf
			},
			Cancel: func(c []field.Element) gpu.Buf {
				buf, ok := cancelBuf[unsafe.SliceData(c)]
				if !ok {
					panic("global: GPU quotient: a cancellation has no device table")
				}
				return buf
			},
			Dst: func([]field.Ext) gpu.Buf { panic("global: GPU quotient: only Accumulate sinks are supported") },
		})
		annBuf := uploadSmall(annInv)
		agg := gpu.Alloc(6 * N)
		prog.AnnInv, prog.Agg, prog.AggPlane = annBuf, agg, N
		prog.Run()

		// --- Interpolate the quotient into its shares (see cosetsToShares) ---
		for k := range ratio {
			gpu.INTT(agg.At(k*n), N, 6, logn)
			gpu.MulTable(agg.At(k*n), agg.At(k*n), N, 6, n, cosetInterpTable(n, ratio, k))
		}
		coefs := shareCoefs(n, ratio)
		coefBuf := uploadSmall(coefs)
		shares := gpu.Alloc(ratio * 6 * n)
		gpu.CombineShares(agg, N, shares, n, 6*n, n, ratio, coefBuf)
		gpu.NTT(shares, n, 6*ratio, logn)
		annBuf.Free()
		agg.Free()
		coefBuf.Free()

		if q.merged != nil {
			mergedShares = append(mergedShares, deviceShares{shares, ratio})
			continue
		}
		for k := range ratio {
			sink(bkt.shares[k], downloadShare(shares.At(k*6*n), n))
		}
		shares.Free()
	}
	if q.merged != nil {
		widest := 0
		for i, sh := range mergedShares {
			if sh.ratio > mergedShares[widest].ratio {
				widest = i
			}
		}
		acc := mergedShares[widest]
		for i, sh := range mergedShares {
			if i != widest {
				gpu.AddWords(acc.buf, sh.buf, sh.ratio*6*n)
			}
		}
		for k := range acc.ratio {
			sink(q.merged[k], downloadShare(acc.buf.At(k*6*n), n))
		}
		for i := range mergedShares {
			mergedShares[i].buf.Free()
		}
	}
}

func ptr[T any](v T) *T { return &v }

// shareCoefs is cosetsToShares' matrix, row-major: g^{-nm}·ω_ratio^{-km}/ratio.
func shareCoefs(n, ratio int) []field.Element {
	var g, gInvN, omegaInv, rowScale field.Element
	g.SetUint64(field.MultiplicativeGen)
	gInvN.ExpInt64(g, int64(n))
	gInvN.Inverse(&gInvN)
	omegaInv.ExpInt64(field.RootOfUnityBy(n*ratio), int64(n))
	omegaInv.Inverse(&omegaInv)
	rowScale = invOf(ratio)
	coefs := make([]field.Element, ratio*ratio)
	for m := range ratio {
		var st field.Element
		st.ExpInt64(omegaInv, int64(m))
		coefs[m*ratio] = rowScale
		for k := 1; k < ratio; k++ {
			coefs[m*ratio+k].Mul(&coefs[m*ratio+k-1], &st)
		}
		rowScale.Mul(&rowScale, &gInvN)
	}
	return coefs
}

// downloadShare returns the host vector of a share's six planes of n values,
// whose download runs in the background until [flushShares], and keeps the
// device copy for the commit of the shares (see [gpu.StashExt]). Only the
// device copy is read before the quotient action returns.
func downloadShare(planes gpu.Buf, n int) []field.Ext {
	aos := gpu.Alloc(6 * n)
	gpu.PlanarToAoS(planes, n, aos, n)
	out := make([]field.Ext, n)
	hugepage.Advise(out)
	pendingShares = append(pendingShares, aos.DownloadExtsAsync(out, func() { gpu.StashExt(out, aos) }))
	return out
}

// pendingShares are the share downloads in flight; only the goroutine
// running the quotient action touches the list.
var pendingShares []*gpu.Pending

// flushShares waits for every share download in flight.
func flushShares() {
	for _, p := range pendingShares {
		p.Wait()
	}
	pendingShares = nil
}
