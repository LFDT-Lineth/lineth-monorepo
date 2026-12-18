//go:build gpu

package gpu

import (
	"sync"
	"unsafe"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
)

// A preload uploads the base columns of a prove before the prove holds the
// device: while another prove runs, on a stream of its own through staging
// buffers of its own, so that the prove finds them on the device. Once the
// prove assigns them, [Preloaded.Stash] hands them to the next commit, as a
// device producer's columns (see [StashBase]), and readers before that commit
// find them with [StashedBase].

// streamPreload is the stream of the preloads, apart from the streams of the
// prove that holds the device.
const streamPreload = 2

var (
	preStageMu sync.Mutex
	preStage   [2]unsafe.Pointer
)

// preloadBudget bounds the device memory of the preloads not yet stashed:
// proves waiting for the device do not fill it. A preload larger than the
// budget runs alone.
const preloadBudget = 3 << 30

var (
	preMu    sync.Mutex
	preCond  = sync.NewCond(&preMu)
	preBytes int
)

// Preloaded holds the device copies of host columns, see [PreloadBase].
type Preloaded struct {
	hosts [][]field.Element
	bufs  []Buf
	bytes int
	once  sync.Once
}

// PreloadBase uploads cols to the device, waiting first while the preloads
// not yet stashed hold the budget. It returns once the upload is done.
func PreloadBase(cols [][]field.Element) *Preloaded {
	if err := Init(); err != nil {
		panic(err)
	}
	p := &Preloaded{}
	for _, c := range cols {
		if len(c) > 0 {
			p.hosts = append(p.hosts, c)
			p.bytes += 4 * len(c)
		}
	}
	preMu.Lock()
	for preBytes > 0 && preBytes+p.bytes > preloadBudget {
		preCond.Wait()
	}
	preBytes += p.bytes
	preMu.Unlock()
	p.bufs = make([]Buf, len(p.hosts))
	for i, h := range p.hosts {
		p.bufs[i] = Alloc(len(h))
	}
	uploadMany(p.bufs, p.hosts, &preStageMu, &preStage, streamPreload, false)
	return p
}

// release returns p's bytes to the budget.
func (p *Preloaded) release() {
	p.once.Do(func() {
		preMu.Lock()
		preBytes -= p.bytes
		preCond.Broadcast()
		preMu.Unlock()
	})
}

// Stash hands the device copies to the next commit (see [StashBase]), which
// takes those of the columns it commits and frees the others.
func (p *Preloaded) Stash() {
	for i, h := range p.hosts {
		StashBase(h, p.bufs[i])
	}
	p.hosts, p.bufs = nil, nil
	p.release()
}

// Free frees the device copies not stashed.
func (p *Preloaded) Free() {
	for i := range p.bufs {
		p.bufs[i].Free()
	}
	p.hosts, p.bufs = nil, nil
	p.release()
}

// StashedBase returns the stashed device copy of host, if any, without taking
// it: the view stays the stash's, valid until the next commit.
func StashedBase(host []field.Element) (Buf, bool) {
	if len(host) == 0 {
		return Buf{}, false
	}
	stashMu.Lock()
	defer stashMu.Unlock()
	e, ok := stash[unsafe.Pointer(unsafe.SliceData(host))]
	if !ok || e.shared || e.words != len(host) {
		return Buf{}, false
	}
	return e.buf.At(0), true
}
