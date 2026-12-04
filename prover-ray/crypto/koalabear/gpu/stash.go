//go:build gpu

package gpu

import (
	"sync"
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
)

// The stash keeps the device copy of columns that a device producer (the GPU
// quotient's shares, the GPU logderivative Z columns, the GPU lookup
// multiplicities and the trace columns they uploaded) has on the device: the next commit copies a stashed column into
// its plaintext on the device instead of packing and uploading the host
// bytes. A stashed copy holds the host column's exact words (gnark's E6
// layout for an extension column), so the commit is unchanged bit for bit.
//
// Entries are keyed by the address of the host column, which the commit
// receives as is when the column is full-size. Every commit empties the
// stash: an entry not taken by the commit that follows its producer is not
// committed in this round.
var (
	stashMu sync.Mutex
	stash   = map[unsafe.Pointer]stashEntry{}
)

type stashEntry struct {
	buf   Buf
	words int
	// shared entries (see [StashExtShared]) are not freed by the stash; fill
	// writes their host column, taken runs once a commit has copied them.
	shared bool
	fill   func()
	taken  func()
}

func (e stashEntry) free() {
	if !e.shared {
		e.buf.Free()
	}
}

// StashExt records aos, which holds host as gnark E6 values, as the device
// copy of host for the next commit. The stash takes ownership of aos.
func StashExt(host []field.Ext, aos Buf) {
	if len(host) == 0 || aos.words < 6*len(host) {
		aos.Free()
		return
	}
	stashMu.Lock()
	defer stashMu.Unlock()
	key := unsafe.Pointer(unsafe.SliceData(host))
	if old, ok := stash[key]; ok {
		old.free()
	}
	stash[key] = stashEntry{buf: aos, words: 6 * len(host)}
}

// StashExtShared is [StashExt] for a host column that holds its values only
// once fill has run (a device-backed column, see wiop.NewDeviceBackedVector):
// the stash borrows aos, and runs fill whenever the host column is read
// instead: a commit reading the host values, or an entry the next commit does
// not take. The commit that copies aos runs taken afterwards, when the owner
// may free it. The owner keeps aos valid until then, or until it calls
// [UnstashShared].
func StashExtShared(host []field.Ext, aos Buf, fill, taken func()) {
	if len(host) == 0 || aos.words < 6*len(host) {
		return
	}
	stashMu.Lock()
	defer stashMu.Unlock()
	key := unsafe.Pointer(unsafe.SliceData(host))
	if old, ok := stash[key]; ok {
		old.free()
	}
	stash[key] = stashEntry{buf: aos, words: 6 * len(host), shared: true, fill: fill, taken: taken}
}

// UnstashShared removes the shared entry of host, if any, without running its
// fill.
func UnstashShared(host []field.Ext) {
	if len(host) == 0 {
		return
	}
	stashMu.Lock()
	defer stashMu.Unlock()
	key := unsafe.Pointer(unsafe.SliceData(host))
	if e, ok := stash[key]; ok && e.shared {
		delete(stash, key)
	}
}

// fillStashed fills the host columns of the shared entries, before a commit
// reads the host columns.
func fillStashed() {
	stashMu.Lock()
	var fills []func()
	for _, e := range stash {
		if e.fill != nil {
			fills = append(fills, e.fill)
		}
	}
	stashMu.Unlock()
	for _, f := range fills {
		f()
	}
}

// StashBase is [StashExt] for a base column: buf holds host's words.
func StashBase(host []field.Element, buf Buf) {
	if len(host) == 0 || buf.words < len(host) {
		buf.Free()
		return
	}
	stashMu.Lock()
	defer stashMu.Unlock()
	key := unsafe.Pointer(unsafe.SliceData(host))
	if old, ok := stash[key]; ok {
		old.free()
	}
	stash[key] = stashEntry{buf: buf, words: len(host)}
}

// takeStash removes and returns the device copy of the host column at p of
// words words, if one is stashed; the caller frees it once copied when owned,
// else runs taken.
func takeStash(p unsafe.Pointer, words int) (b Buf, owned bool, taken func(), ok bool) {
	stashMu.Lock()
	e, ok := stash[p]
	if !ok {
		stashMu.Unlock()
		return Buf{}, false, nil, false
	}
	delete(stash, p)
	stashMu.Unlock()
	if e.words != words {
		if e.fill != nil {
			e.fill() // the commit reads the host column
		}
		e.free()
		return Buf{}, false, nil, false
	}
	return e.buf, !e.shared, e.taken, true
}

// dropStash frees every stashed copy, and fills the host columns of the
// shared entries: a later commit reads them on the host.
func dropStash() {
	stashMu.Lock()
	var fills []func()
	for k, e := range stash {
		if e.fill != nil {
			fills = append(fills, e.fill)
		}
		e.free()
		delete(stash, k)
	}
	stashMu.Unlock()
	for _, f := range fills {
		f()
	}
}
