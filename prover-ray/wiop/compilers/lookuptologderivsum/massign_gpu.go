//go:build gpu

package lookuptologderivsum

import (
	"os"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/crypto/koalabear/gpu"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/wiop"
)

// The GPU multiplicities: [mAssignmentBatch.Run] on the device, with the same
// M columns, under PROVER_ACCEL=gpu.

func init() {
	if os.Getenv("PROVER_ACCEL") == "gpu" {
		mAccel = gpuM
	}
}

// gpuM runs the hash join of every task of b in one device table, the tasks
// told apart by their index, with one hashing scalar for the batch (any
// scalar does: see [mAssignmentTask]). It declines when a fragment reads an
// extension column, and when the device finds an error, for the CPU to raise
// it.
func gpuM(b *mAssignmentBatch, rt *wiop.Runtime) bool {
	if !gpuSupported(b, rt) {
		return false
	}
	var alpha field.Ext
	alpha.MustSetRandom()

	cols := newDeviceColumns(rt)
	defer cols.release()

	type mOut struct {
		col    *wiop.Column
		offset int
		n      int
	}
	var (
		table, lookedUp []gpu.LookupFrag
		outs            []mOut
		total           int
	)
	for ti, t := range b.tasks {
		for frag, it := range t.includings {
			n := it.module.RuntimeSize(rt)
			head := headNone
			if t.prependOneOnAOk {
				head = headOne
				if it.selector != nil {
					head = headSelector
				}
			}
			f := cols.frag(ti, n, alpha, it.cols, head)
			if head == headSelector {
				f.HeadSel = cols.get(it.selector, n)
			}
			f.Offset = total
			table = append(table, f)
			outs = append(outs, mOut{col: t.ms[frag], offset: total, n: n})
			total += n
		}
		for _, inc := range t.included {
			n := inc.module.RuntimeSize(rt)
			head := headNone
			if t.prependOneOnAOk {
				head = headOne
			}
			f := cols.frag(ti, n, alpha, inc.cols, head)
			if inc.selector != nil {
				sel := cols.get(inc.selector, n)
				f.Filter = &sel
			}
			lookedUp = append(lookedUp, f)
		}
	}

	cols.upload()
	counts, ok := gpu.Multiplicities(table, lookedUp, total)
	if !ok {
		return false
	}
	defer counts.Free()
	// One download of every M column.
	all := make([]field.Element, total)
	counts.DownloadElements(all)
	ms := make([][]field.Element, len(outs))
	for i, o := range outs {
		ms[i] = all[o.offset : o.offset+o.n : o.offset+o.n]
	}

	for i, o := range outs {
		rt.AssignColumn(o.col, &wiop.ConcreteVector{Plain: field.VecFromBase(ms[i])})
		// The commit of the round takes M from the device.
		dev := gpu.Alloc(o.n)
		gpu.Copy(dev, counts.At(o.offset), o.n)
		gpu.StashBase(ms[i], dev)
	}
	cols.stash()
	return true
}

// gpuSupported reports whether every column b reads is a base column.
func gpuSupported(b *mAssignmentBatch, rt *wiop.Runtime) bool {
	base := func(cv *wiop.ColumnView) bool {
		return cv == nil || (!cv.Column.IsExtension && rt.GetColumnAssignment(cv.Column).Plain.IsBase())
	}
	entries := func(es []wiop.TableEntry) bool {
		for _, e := range es {
			if cv, ok := wiop.EntryView(e); ok && !base(cv) {
				return false
			}
		}
		return true
	}
	for _, t := range b.tasks {
		for _, it := range t.includings {
			if !entries(it.cols) || !base(it.selector) {
				return false
			}
		}
		for _, inc := range t.included {
			if !entries(inc.cols) || !base(inc.selector) {
				return false
			}
		}
	}
	return true
}

// deviceColumns uploads each column a batch reads once, written down to its
// module's size as the commit writes it down.
type deviceColumns struct {
	rt   *wiop.Runtime
	bufs map[*wiop.Column]gpu.Buf
	// full holds the columns uploaded as they are assigned (full-size), for
	// the stash; the others are padded copies.
	full map[*wiop.Column][]field.Element
	// stashed holds the columns read from the stash, which keeps them.
	stashed map[*wiop.Column]gpu.Buf
	// The uploads queued by get, run by upload.
	dsts []gpu.Buf
	srcs [][]field.Element
}

// queue records the upload of src into buf, done by [deviceColumns.upload].
func (d *deviceColumns) queue(buf gpu.Buf, src []field.Element) {
	d.dsts, d.srcs = append(d.dsts, buf), append(d.srcs, src)
}

// upload copies the queued columns to the device, in one pipelined upload.
func (d *deviceColumns) upload() {
	gpu.UploadMany(d.dsts, d.srcs)
	d.dsts, d.srcs = nil, nil
}

func newDeviceColumns(rt *wiop.Runtime) *deviceColumns {
	return &deviceColumns{rt: rt, bufs: map[*wiop.Column]gpu.Buf{}, full: map[*wiop.Column][]field.Element{}, stashed: map[*wiop.Column]gpu.Buf{}}
}

// get returns the column of cv over n rows, as [columnReader] reads it.
func (d *deviceColumns) get(cv *wiop.ColumnView, n int) gpu.LookupCol {
	col := cv.Column
	buf, ok := d.bufs[col]
	if !ok {
		buf, ok = d.stashed[col]
	}
	if !ok {
		a := d.rt.GetColumnAssignment(col)
		plain := a.Plain.AsBase()
		if len(plain) == n {
			// Uploaded ahead of the prove (see gpu.PreloadBase): the stash's.
			if sb, ok := gpu.StashedBase(plain); ok {
				d.stashed[col] = sb
				return gpu.LookupCol{Buf: sb, N: n, Shift: ((cv.ShiftingOffset % n) + n) % n}
			}
		}
		buf = gpu.Alloc(n)
		if len(plain) == n {
			d.queue(buf, plain)
			d.full[col] = plain
		} else {
			padded := make([]field.Element, n)
			start := 0
			if col.Module.Padding == wiop.PaddingDirectionLeft {
				start = n - len(plain)
			}
			field.VecFillBase(padded[:start], a.Padding)
			copy(padded[start:], plain)
			field.VecFillBase(padded[start+len(plain):], a.Padding)
			d.queue(buf, padded)
		}
		d.bufs[col] = buf
	}
	return gpu.LookupCol{Buf: buf, N: n, Shift: ((cv.ShiftingOffset % n) + n) % n}
}

// frag returns the fragment of task ti hashing the entries es over n rows as
// [rowHasher] does, but for the head, which the caller completes.
func (d *deviceColumns) frag(ti, n int, alpha field.Ext, es []wiop.TableEntry, head headKind) gpu.LookupFrag {
	f := gpu.LookupFrag{Task: ti, N: n}
	switch head {
	case headOne:
		f.Head = gpu.LookupHeadOne
	case headSelector:
		f.Head = gpu.LookupHeadSelector
	}
	var pow field.Ext
	pow.SetOne()
	if head != headNone {
		pow = alpha
	}
	for _, e := range es {
		if c, ok := wiop.EntryConst(e); ok {
			var term field.Ext
			term.MulByElement(&pow, &c)
			f.Const.Add(&f.Const, &term)
		} else {
			cv, _ := wiop.EntryView(e)
			f.Cols = append(f.Cols, d.get(cv, n))
			f.Coefs = append(f.Coefs, pow)
		}
		pow.Mul(&pow, &alpha)
	}
	return f
}

// stash hands the full-size columns to the commit of the round (see
// [gpu.StashBase]); release then frees the others.
func (d *deviceColumns) stash() {
	for col, plain := range d.full {
		gpu.StashBase(plain, d.bufs[col])
		delete(d.bufs, col)
	}
}

func (d *deviceColumns) release() {
	for col := range d.bufs {
		b := d.bufs[col]
		b.Free()
	}
}
