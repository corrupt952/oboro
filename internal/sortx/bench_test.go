package sortx

import (
	"cmp"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"testing"
)

func bench[T any](b *testing.B, name string, n int, value func() T, prepare func([]T), ours, std func([]T)) {
	arrays := make([][]T, max(1, 1<<16/n))
	for i := range arrays {
		arrays[i] = make([]T, n)
		for j := range arrays[i] {
			arrays[i][j] = value()
		}
		if prepare != nil {
			prepare(arrays[i])
		}
	}
	s := make([]T, n)
	for _, v := range []struct {
		name string
		sort func([]T)
	}{{"sortx", ours}, {"slices", std}} {
		b.Run(fmt.Sprintf("%s/n=%d/%s", name, n, v.name), func(b *testing.B) {
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				copy(s, arrays[i%len(arrays)])
				v.sort(s)
				i++
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(n), "ns/elem")
		})
	}
}

func BenchmarkSort(b *testing.B) {
	r := rand.New(rand.NewPCG(1, 1))
	random := func() int64 { return int64(r.Uint64()) }
	word := func() string { return strconv.FormatUint(r.Uint64(), 36) }
	less := func(a, b int64) (bool, error) { return a < b, nil }
	stdFunc := func(s []int64) { slices.SortFunc(s, cmp.Compare[int64]) }
	ourFunc := func(s []int64) { Func(s, less) }
	d := &data[int64]{less: less}
	for _, n := range []int{10, 100, 1000, 100000} {
		bench(b, "Ints/random", n, random, nil, Ints, slices.Sort)
		bench(b, "Ints/small", n, func() int64 { return r.Int64N(int64(n)) }, nil, Ints, slices.Sort)
		bench(b, "Ints/sorted", n, random, slices.Sort, Ints, slices.Sort)
		bench(b, "Floats/random", n, r.Float64, nil, func(s []float64) { Floats(s) }, slices.Sort)
		bench(b, "Strings/random", n, word, nil, Strings, slices.Sort)
		bench(b, "Strings/prefix", n, func() string { return "common/prefix/" + word() }, nil, Strings, slices.Sort)
		bench(b, "Func/random", n, random, nil, ourFunc, stdFunc)
		bench(b, "Func/sorted", n, random, slices.Sort, ourFunc, stdFunc)
		bench(b, "Func/strings", n, word, nil,
			func(s []string) { Func(s, func(a, b string) (bool, error) { return a < b, nil }) },
			func(s []string) { slices.SortFunc(s, cmp.Compare[string]) })
		bench(b, "Sort/random", n, random, nil, func(s []int64) { d.s = s; Sort(d, len(s)) }, stdFunc)
	}
}
