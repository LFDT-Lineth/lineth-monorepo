package zkcdriver

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/LFDT-Lineth/lineth-monorepo/prover-ray/maths/koalabear/field"
)

// ZZSlowColumnCopy makes [copyColumn] copy element by element, as before it
// read the storage, to measure the difference.
var ZZSlowColumnCopy bool

// ZZColumnCopyReport compares [copyColumn] with the element-by-element copy
// on every column of the shard, on one goroutine, and reports where the
// cells are stored and how long each copy takes. It returns an error at the
// first element where the two differ.
func ZZColumnCopyReport(shard Shard) (string, error) {
	type agg struct{ cols, cells int }
	byType := map[string]*agg{}
	var slow, fast time.Duration
	var cells, fallback int
	for modID := range shard.Width() {
		mod := shard.Module(modID)
		for id := range mod.Width() {
			col := mod.Column(id)
			if col == nil {
				continue
			}
			n := int(col.Len())
			a, b := make([]field.Element, n), make([]field.Element, n)
			s := time.Now()
			copyByGet(a, col)
			slow += time.Since(s)
			s = time.Now()
			copyColumn(b, col)
			fast += time.Since(s)
			for i := range a {
				if a[i] != b[i] {
					return "", fmt.Errorf("module %s column %d (%T): element %d differs: %v against %v",
						mod.Name(), id, col, i, b[i], a[i])
				}
			}
			if !copyKnown(make([]field.Element, n), reflect.ValueOf(col)) {
				fallback += n
			}
			k := shortType(col)
			if byType[k] == nil {
				byType[k] = &agg{}
			}
			byType[k].cols++
			byType[k].cells += n
			cells += n
		}
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d cells; element by element %v, fast %v (%.1f×); %d cells fell back to Get\n",
		cells, slow.Round(time.Millisecond), fast.Round(time.Millisecond), slow.Seconds()/fast.Seconds(), fallback)
	keys := make([]string, 0, len(byType))
	for k := range byType {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(x, y string) int { return byType[y].cells - byType[x].cells })
	for _, k := range keys {
		fmt.Fprintf(&sb, "  %-70s %5d cols %11d cells (%4.1f%%)\n", k, byType[k].cols, byType[k].cells,
			100*float64(byType[k].cells)/float64(cells))
	}
	return sb.String(), nil
}

func shortType(v any) string {
	s := fmt.Sprintf("%T", v)
	s = strings.ReplaceAll(s, "github.com/LFDT-Lineth/zkc/pkg/util/field/koalabear.", "")
	s = strings.ReplaceAll(s, "github.com/LFDT-Lineth/zkc/pkg/util/collection/array.", "")
	return s
}
