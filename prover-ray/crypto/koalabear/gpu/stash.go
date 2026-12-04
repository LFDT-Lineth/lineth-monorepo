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
		old.buf.Free()
	}
	stash[key] = stashEntry{buf: aos, words: 6 * len(host)}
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
		old.buf.Free()
	}
	stash[key] = stashEntry{buf: buf, words: len(host)}
}

// takeStash removes and returns the device copy of the host column at p of
// words words, if one is stashed.
func takeStash(p unsafe.Pointer, words int) (Buf, bool) {
	stashMu.Lock()
	defer stashMu.Unlock()
	e, ok := stash[p]
	if !ok {
		return Buf{}, false
	}
	delete(stash, p)
	if e.words != words {
		e.buf.Free()
		return Buf{}, false
	}
	return e.buf, true
}

// dropStash frees every stashed copy.
func dropStash() {
	stashMu.Lock()
	defer stashMu.Unlock()
	for k, e := range stash {
		e.buf.Free()
		delete(stash, k)
	}
}
