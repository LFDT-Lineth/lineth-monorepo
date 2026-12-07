//go:build gpu

package gpu

import (
	"os"
	"testing"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
)

func TestZZPermuteRate(t *testing.T) {
	if os.Getenv("GPU_BENCH") == "" {
		t.Skip("set GPU_BENCH=1")
	}
	n := 1 << 24
	st := make([]field.Element, 16*n)
	for i := range st {
		st[i].SetUint64(uint64(i))
	}
	for range 3 {
		d, err := Permute(st)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%d permutations in %v: %.1f M/ms", n, d, float64(n)/float64(d.Microseconds())/1000)
	}
}

func TestZZNTTRate(t *testing.T) {
	if os.Getenv("GPU_BENCH") == "" {
		t.Skip("set GPU_BENCH=1")
	}
	for _, sh := range []struct{ logn, cols int }{{21, 64}, {19, 256}, {16, 256}, {22, 64}, {12, 32768}} {
		n := 1 << sh.logn
		b := Alloc(n * sh.cols)
		for range 2 {
			Sync()
			s := time.Now()
			INTT(b, n, sh.cols, sh.logn)
			Sync()
			di := time.Since(s)
			s = time.Now()
			NTT(b, n, sh.cols, sh.logn)
			Sync()
			dn := time.Since(s)
			gb := float64(4*n*sh.cols) / 1e9
			t.Logf("logn %d x %d cols (%.2f GB): intt %v (%.0f GB/s per pass-rw), ntt %v (%.0f)", sh.logn, sh.cols, gb, di, 2*gb/di.Seconds(), dn, 2*gb/dn.Seconds())
		}
		b.Free()
	}
}

func TestZZCopyRate(t *testing.T) {
	if os.Getenv("GPU_BENCH") == "" {
		t.Skip("set GPU_BENCH=1")
	}
	n := 1 << 27
	a, b := Alloc(n), Alloc(n)
	for range 3 {
		Sync()
		s := time.Now()
		Copy(b, a, n)
		Sync()
		d := time.Since(s)
		t.Logf("copy %d MB: %v, %.0f GB/s r+w", 4*n>>20, d, float64(8*n)/1e9/d.Seconds())
	}
}
