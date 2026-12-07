//go:build gpu

package global

import (
	"fmt"
	"math/bits"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/gpu"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/utils/parallel"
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
	gpuCheck     bool
	gpuTiming    bool
	gpuPhases    bool // PROVER_ACCEL_PHASES=1: also time the phases of the larger modules
	gpuPhasesMin = 1 << 16
	// cpuQuotientMax is the largest n·R of the modules whose quotient runs on
	// the CPU (PROVER_ACCEL_CPU_QUOTIENT).
	cpuQuotientMax = 1 << 12
)

func init() {
	if os.Getenv("PROVER_ACCEL") == "gpu" {
		quotientAccel = gpuQuotients
		evalAccel = gpuEval
		gpuCheck = os.Getenv("PROVER_ACCEL_CHECK") != ""
		gpuTiming = os.Getenv("PROVER_ACCEL_TIMING") != ""
		gpuPhases = os.Getenv("PROVER_ACCEL_PHASES") != ""
		if gpuCheck {
			cpuQuotientMax = 0 // check the device on every module, small ones included
		}
		if v, err := strconv.Atoi(os.Getenv("PROVER_ACCEL_CPU_QUOTIENT")); err == nil {
			cpuQuotientMax = v
		}
		if os.Getenv("PROVER_ACCEL_PHASES") == "all" {
			gpuPhasesMin = 0
		}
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

// gpuQuotients runs the modules qs on the device in turn, their programs
// prepared on the CPU cores ahead of it (see [quotientPrep]).
func gpuQuotients(all []*moduleQuotient, rt *wiop.Runtime, sink shareSink) {
	// Small modules run on the CPU cores, alongside the device: on the
	// device, their launches and transfers would cost more than their work.
	var qs, small []*moduleQuotient
	var smallCost []int
	for _, q := range all {
		if nR := q.m.RuntimeSize(rt) * q.maxRatio; nR <= cpuQuotientMax {
			small = append(small, q)
			smallCost = append(smallCost, nR*len(q.rootCols))
		} else {
			qs = append(qs, q)
		}
	}
	cpuDone := make(chan any, 1)
	go func() {
		defer func() { cpuDone <- recover() }()
		parallel.ExecuteLargestFirst(smallCost, func(i, _ int) { small[i].run(rt, sink) })
	}()
	defer func() {
		if v := <-cpuDone; v != nil {
			panic(v)
		}
	}()

	type prepared struct {
		p      *quotientPrep
		panicV any
	}
	results := make([]chan prepared, len(qs))
	for i := range results {
		results[i] = make(chan prepared, 1)
	}
	next := make(chan int, len(qs))
	for i := range qs {
		next <- i
	}
	close(next)
	for range min(runtime.GOMAXPROCS(0), len(qs)) {
		go func() {
			for i := range next {
				func() {
					defer func() {
						if v := recover(); v != nil {
							results[i] <- prepared{panicV: v}
						}
					}()
					results[i] <- prepared{p: qs[i].prepareGPU(rt)}
				}()
			}
		}()
	}
	for i, q := range qs {
		r := <-results[i]
		if r.panicV != nil {
			panic(r.panicV)
		}
		gpuQuotient(q, rt, sink, r.p)
	}
}

// gpuQuotient is [moduleQuotient.run] on the device, with the programs of
// prep.
func gpuQuotient(q *moduleQuotient, rt *wiop.Runtime, sink shareSink, prep *quotientPrep) {
	start := time.Now()
	if !gpuCheck {
		q.runPrepared(rt, sink, prep)
	} else {
		got := map[*wiop.Column]*wiop.ConcreteVector{}
		q.runPrepared(rt, func(col *wiop.Column, share *wiop.ConcreteVector) { got[col] = share }, prep)
		n := 0
		q.run(rt, func(col *wiop.Column, share *wiop.ConcreteVector) {
			g, ok := got[col]
			if ok {
				g.Materialize()
			}
			if !ok || !slices.Equal(g.Plain.AsExt(), share.Plain.AsExt()) {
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

// quotientPrep is the CPU part of the GPU quotient of a module, which
// depends on no device buffer: the bucket programs, lowered and compiled
// over host placeholder tables (tokens), which [moduleQuotient.runPrepared]
// binds to the device tables. Modules are prepared concurrently, ahead of
// the device.
type quotientPrep struct {
	toksBase [][]field.Element
	toksExt  [][]field.Ext
	colTok   map[wiop.ObjectID]int // column -> index in toksBase or toksExt
	selPos   []int                 // the Lagrange selector positions
	selTok   map[int][]field.Element
	cancels  [][]int // the cancelled positions of each cancellation token
	cancelTk [][]field.Element
	exports  []vecprog.Export // one per bucket
}

// prepareGPU lowers and compiles the bucket programs of q.
func (q *moduleQuotient) prepareGPU(rt *wiop.Runtime) *quotientPrep {
	n := q.m.RuntimeSize(rt)
	R := q.maxRatio
	coinExt := rt.GetCoinValue(q.mergeCoin).Ext
	p := &quotientPrep{colTok: map[wiop.ObjectID]int{}, selTok: map[int][]field.Element{}}
	for _, col := range q.rootCols {
		if col.IsExtension {
			p.colTok[col.Context.ID] = len(p.toksExt)
			p.toksExt = append(p.toksExt, make([]field.Ext, 1))
		} else {
			p.colTok[col.Context.ID] = len(p.toksBase)
			p.toksBase = append(p.toksBase, make([]field.Element, 1))
		}
	}
	for i := range q.buckets {
		for _, v := range bktVanishings(&q.buckets[i]) {
			pos := map[int]struct{}{}
			collectLagrangeSelectorPositions(v.Expression, pos)
			for ps := range pos {
				if _, ok := p.selTok[ps]; !ok {
					p.selTok[ps] = make([]field.Element, 1)
					p.selPos = append(p.selPos, ps)
				}
			}
		}
	}
	slices.Sort(p.selPos)
	cancelTok := map[string][]field.Element{}
	cancellation := func(cancelled []int) []field.Element {
		if len(cancelled) == 0 {
			return nil
		}
		key := fmt.Sprint(cancelled)
		if tok, ok := cancelTok[key]; ok {
			return tok
		}
		tok := make([]field.Element, 1)
		cancelTok[key] = tok
		p.cancels = append(p.cancels, cancelled)
		p.cancelTk = append(p.cancelTk, tok)
		return tok
	}
	var coinPow field.Ext
	coinPow.SetOne()
	for bi := range q.buckets {
		bkt := &q.buckets[bi]
		ratio := bkt.ratio
		if q.merged == nil {
			coinPow.SetOne()
		}
		b := vecprog.NewBuilder()
		leaf := func(expr wiop.Expression) int {
			switch e := expr.(type) {
			case *wiop.ColumnView:
				offset := ((e.ShiftingOffset % n) + n) % n
				if e.Column.IsExtension {
					return b.Ext(p.toksExt[p.colTok[e.Column.Context.ID]], offset)
				}
				return b.Base(p.toksBase[p.colTok[e.Column.Context.ID]], offset)
			case *wiop.LagrangeSelector:
				return b.Base(p.selTok[e.Position], 0)
			}
			panic(fmt.Sprintf("wiop/compilers: unsupported expression type %T in the quotient", expr))
		}
		lowering := wiop.NewExpressionLowering(rt, b, leaf)
		for _, v := range bktVanishings(bkt) {
			b.Accumulate(lowering.Lower(v.Expression), cancellation(v.CancelledPositions), coinPow)
			coinPow.Mul(&coinPow, &coinExt)
		}
		p.exports = append(p.exports, b.Compile(n, ratio, R/ratio).Export())
	}
	return p
}

// runPrepared is [moduleQuotient.run] on the device, with the programs of
// prep.
func (q *moduleQuotient) runPrepared(rt *wiop.Runtime, sink shareSink, prep *quotientPrep) {
	n := q.m.RuntimeSize(rt)
	if !q.m.IsDynamic() && n != q.m.Size() {
		panic(fmt.Sprintf("wiop/compilers: global quotient prover action called with runtime size %d but module size is %d", n, q.m.Size()))
	}
	logn := bits.Len(uint(n)) - 1
	R := q.maxRatio
	nR := n * R
	var ph []string
	phStart := time.Now()
	phase := func(name string) {
		if gpuPhases && n >= gpuPhasesMin {
			gpu.Sync()
			ph = append(ph, fmt.Sprintf("%s %.2f", name, float64(time.Since(phStart).Microseconds())/1000))
			phStart = time.Now()
		}
	}
	defer func() {
		if len(ph) > 0 {
			logrus.Infof("[gpu quotient phases] %s n %d: %s ms", q.m.Context.Path(), n, strings.Join(ph, ", "))
		}
	}()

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
		cv := rt.PeekColumnAssignment(col)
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
		cv.Materialize()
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
	phase("load")
	gpu.INTT(T, nR, planes, logn)
	phase("intt")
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
		gpu.NTTScaled(T.At(k*n), T, nR, P, logn, cosetEvalTable(n, R, k))
	}
	phase(fmt.Sprintf("cosets(%d planes)", planes))

	// Leaves: the placeholder host tables of prep, each standing for a
	// device table.
	leafBase := map[*field.Element]gpu.Leaf{}
	leafExt := map[*field.Ext]gpu.Leaf{}
	for c, col := range q.rootCols {
		lf := gpu.Leaf{Table: T.At(planeOf[c] * nR), PlaneStride: nR}
		if col.IsExtension {
			leafExt[&prep.toksExt[prep.colTok[col.Context.ID]][0]] = lf
		} else {
			leafBase[&prep.toksBase[prep.colTok[col.Context.ID]][0]] = lf
		}
	}

	// Lagrange selectors and cancellations, on the device.
	var owned []gpu.Buf
	defer func() {
		for i := range owned {
			owned[i].Free()
		}
	}()
	for _, p := range prep.selPos {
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
		leafBase[&prep.selTok[p][0]] = gpu.Leaf{Table: out}
	}
	cancelBuf := map[*field.Element]gpu.Buf{}
	for i, cancelled := range prep.cancels {
		omega := field.RootOfUnityBy(n)
		roots := make([]field.Element, len(cancelled)+1)
		for j, pos := range cancelled {
			if pos < 0 {
				pos += n
			}
			roots[j].ExpInt64(omega, int64(pos))
		}
		roots[len(cancelled)].SetOne()
		rootsBuf := uploadSmall(roots)
		out := gpu.Alloc(nR)
		gpu.Cancellation(out, n, R, shiftsTable(n, R), rootPowers(n), rootsBuf, len(cancelled))
		owned = append(owned, rootsBuf, out)
		cancelBuf[&prep.cancelTk[i][0]] = out
	}
	phase("selectors")

	// --- Buckets ---
	type deviceShares struct {
		buf   gpu.Buf
		ratio int
	}
	var mergedShares []deviceShares
	for bi := range q.buckets {
		bkt := &q.buckets[bi]
		ratio := bkt.ratio
		N := n * ratio
		annInv := bkt.annInv
		if annInv == nil {
			annInv = annihilatorInverses(n, ratio)
		}
		ex := prep.exports[bi]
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
		phase(fmt.Sprintf("program(r%d)", ratio))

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
		phase("shares")

		if q.merged != nil {
			mergedShares = append(mergedShares, deviceShares{shares, ratio})
			continue
		}
		for k := range ratio {
			sink(bkt.shares[k], downloadShare(rt, bkt.shares[k], shares.At(k*6*n), n))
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
			sink(q.merged[k], downloadShare(rt, q.merged[k], acc.buf.At(k*6*n), n))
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

// downloadShare returns a share, six planes of n values, as a device-backed
// column (see [gpuprog.DeviceBackedExt]).
func downloadShare(rt *wiop.Runtime, col *wiop.Column, planes gpu.Buf, n int) *wiop.ConcreteVector {
	aos := gpu.Alloc(6 * n)
	gpu.PlanarToAoS(planes, n, aos, n)
	return gpuprog.DeviceBackedExt(rt, col, aos, n)
}
