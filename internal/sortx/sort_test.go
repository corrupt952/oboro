package sortx

import (
	"cmp"
	"errors"
	"math"
	"math/bits"
	"math/rand/v2"
	"slices"
	"testing"
)

type data[T any] struct {
	s        []T
	less     func(a, b T) (bool, error)
	swaps    int
	failSwap int
}

func (d *data[T]) Less(i, j int) (bool, error) { return d.less(d.s[i], d.s[j]) }

func (d *data[T]) Swap(i, j int) error {
	if d.swaps++; d.swaps == d.failSwap {
		return errBoom
	}
	d.s[i], d.s[j] = d.s[j], d.s[i]
	return nil
}

var errBoom = errors.New("boom")

type lessFunc = func(a, b int) (bool, error)

var sorts = []struct {
	name string
	sort func(s []int, less lessFunc) error
}{
	{"Func", func(s []int, less lessFunc) error { return Func(s, less) }},
	{"Sort", func(s []int, less lessFunc) error { return Sort(&data[int]{s: s, less: less}, len(s)) }},
	{"heapSort", func(s []int, less lessFunc) error { return heapSort(&data[int]{s: s, less: less}, len(s)) }},
}

func orders(r *rand.Rand) map[string]func(a, b int) bool {
	toggle := false
	return map[string]func(a, b int) bool{
		"valid":     func(a, b int) bool { return a < b },
		"true":      func(a, b int) bool { return true },
		"false":     func(a, b int) bool { return false },
		"<=":        func(a, b int) bool { return a <= b },
		"few <=":    func(a, b int) bool { return a/4 <= b/4 },
		"random":    func(a, b int) bool { return r.IntN(2) == 0 },
		"mostly":    func(a, b int) bool { return a < b != (r.IntN(8) == 0) },
		"rare":      func(a, b int) bool { return r.IntN(20) == 0 },
		"alternate": func(a, b int) bool { toggle = !toggle; return toggle },
		"cyclic":    func(a, b int) bool { return (b-a+300)%3 == 1 },
	}
}

func isPermutation(s []int) bool {
	c := slices.Clone(s)
	slices.Sort(c)
	for i, v := range c {
		if v != i {
			return false
		}
	}
	return true
}

func TestInconsistent(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	runs := 0
	maxN := 300
	if testing.Short() {
		maxN = 40
	}
	for name, order := range orders(r) {
		for _, sort := range sorts {
			for n := 0; n <= maxN; n++ {
				if n > 70 && n%23 != 0 {
					continue
				}
				a := r.Perm(n)
				switch r.IntN(4) {
				case 0:
					slices.Sort(a)
				case 1:
					slices.Sort(a[:n/2])
				}
				for fail := 1; ; fail++ {
					s, calls := slices.Clone(a), 0
					err := sort.sort(s, func(a, b int) (bool, error) {
						if calls++; calls == fail {
							return calls%2 == 0, errBoom
						}
						if calls > fail {
							t.Fatal("called again after an error")
						}
						return order(a, b), nil
					})
					runs++
					if !isPermutation(s) {
						t.Fatalf("%s, %s, n = %d, fail = %d: %v is no permutation", sort.name, name, n, fail, s)
					}
					limit := n*bits.Len(uint(n)) + 8
					if sort.name == "heapSort" {
						limit *= 2
					}
					if calls > limit {
						t.Fatalf("%s, %s, n = %d: %d calls", sort.name, name, n, calls)
					}
					if (calls >= fail) != (err == errBoom) || err != nil && err != errBoom && err != ErrInvalidOrder {
						t.Fatalf("%s, %s, n = %d, fail = %d: error %v", sort.name, name, n, fail, err)
					}
					if name == "valid" && err == ErrInvalidOrder {
						t.Fatalf("%s: a valid order was refused", sort.name)
					}
					if err != errBoom {
						if name == "valid" && !slices.IsSorted(s) {
							t.Fatalf("%s: not sorted: %v", sort.name, s)
						}
						break
					}
				}
			}
		}
	}
	t.Logf("%d sorts", runs)
}

func TestAlwaysTrue(t *testing.T) {
	for n := range 200 {
		for _, sort := range sorts[:2] {
			err := sort.sort(rand.Perm(n), func(a, b int) (bool, error) { return true, nil })
			if (err == ErrInvalidOrder) != (n >= 4) {
				t.Errorf("%s, n = %d: %v", sort.name, n, err)
			}
		}
	}
}

func TestValidOrders(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	for i := range 40000 {
		n := r.IntN(60)
		if i%100 == 0 {
			n = r.IntN(5000)
		}
		div := 1 + r.IntN(n+1)
		run := 1 + r.IntN(n+1)
		a := r.Perm(n)
		for part := range slices.Chunk(a, run) {
			if r.IntN(2) == 0 {
				slices.Sort(part)
			} else if r.IntN(2) == 0 {
				slices.Sort(part)
				slices.Reverse(part)
			}
		}
		want := slices.Clone(a)
		slices.SortStableFunc(want, func(a, b int) int { return cmp.Compare(a/div, b/div) })
		for _, sort := range sorts {
			s := slices.Clone(a)
			if err := sort.sort(s, func(a, b int) (bool, error) { return a/div < b/div, nil }); err != nil {
				t.Fatal(sort.name, err)
			}
			if sort.name == "heapSort" {
				if !isPermutation(s) || !slices.IsSortedFunc(s, func(a, b int) int { return cmp.Compare(a/div, b/div) }) {
					t.Fatalf("heapSort: %v", s)
				}
			} else if !slices.Equal(s, want) {
				t.Fatalf("%s of %v:\ngot  %v\nwant %v", sort.name, a, s, want)
			}
		}
	}
}

func TestPanicInLess(t *testing.T) {
	for n := 2; n < 80; n++ {
		a := rand.Perm(n)
		for fail, done := 1, false; !done; fail++ {
			s, calls := slices.Clone(a), 0
			func() {
				defer func() { done = recover() == nil }()
				Func(s, func(a, b int) (bool, error) {
					if calls++; calls == fail {
						panic("boom")
					}
					return a < b, nil
				})
			}()
			if !isPermutation(s) {
				t.Fatalf("n = %d, fail = %d: %v", n, fail, s)
			}
		}
	}
}

func TestSwapErrors(t *testing.T) {
	less := func(a, b int) (bool, error) { return a < b, nil }
	for n := range 40 {
		a := rand.Perm(n)
		for _, sort := range []func(Data, int) error{Sort, heapSort} {
			for fail := 1; ; fail++ {
				d := &data[int]{s: slices.Clone(a), less: less, failSwap: fail}
				err := sort(d, n)
				if !isPermutation(d.s) {
					t.Fatalf("n = %d, fail = %d: %v", n, fail, d.s)
				}
				if (err == errBoom) != (d.swaps >= fail) || d.swaps > fail {
					t.Fatalf("n = %d, fail = %d: %v after %d swaps", n, fail, err, d.swaps)
				}
				if err == nil {
					break
				}
			}
		}
	}
}

func TestMutation(t *testing.T) {
	r := rand.New(rand.NewPCG(9, 10))
	for range 5000 {
		n := r.IntN(100)
		for _, sort := range sorts {
			s := r.Perm(n)
			sort.sort(s, func(a, b int) (bool, error) {
				s[r.IntN(n)] = r.IntN(n)
				return a < b, nil
			})
		}
	}
}

func TestNative(t *testing.T) {
	r := rand.New(rand.NewPCG(11, 12))
	trials := 3000
	if testing.Short() {
		trials = 300
	}
	for i := range trials {
		n := r.IntN(3000)
		if i%2 == 0 {
			n = r.IntN(40)
		}
		shift := r.IntN(64)
		ints, floats := make([]int64, n), make([]float64, n)
		nans := 0
		for i := range n {
			ints[i] = int64(r.Uint64()) >> shift
			floats[i] = math.Float64frombits(r.Uint64())
			if r.IntN(8) == 0 {
				floats[i] = math.NaN()
			}
			if floats[i] != floats[i] {
				nans++
			}
		}
		if i%5 == 0 {
			slices.Sort(ints)
			slices.Reverse(ints)
		}
		want := slices.Clone(ints)
		slices.Sort(want)
		if Ints(ints); !slices.Equal(ints, want) {
			t.Fatal("Ints")
		}
		wantFloats := slices.Clone(floats)
		slices.Sort(wantFloats)
		if err := Floats(floats); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(floats[nans:], wantFloats[nans:]) {
			t.Fatal("Floats")
		}
		for _, f := range floats[:nans] {
			if f == f {
				t.Fatal("NaNs should come first")
			}
		}
	}
}

func TestStrings(t *testing.T) {
	r := rand.New(rand.NewPCG(13, 14))
	trials := 8000
	if testing.Short() {
		trials = 800
	}
	for i := range trials {
		s := make([]string, r.IntN(50)*r.IntN(50))
		size, letters := 1+r.IntN(40), 1+r.IntN(3)
		for i := range s {
			b := make([]byte, r.IntN(size))
			for i := range b {
				b[i] = byte(r.IntN(letters)) * 127
			}
			s[i] = string(b)
			if i > 0 && r.IntN(3) == 0 {
				s[i] = s[r.IntN(i)] + s[i]
			}
		}
		if i%10 < 2 {
			for i := range s {
				s[i] = string(make([]byte, i))
			}
			r.Shuffle(len(s), func(i, j int) { s[i], s[j] = s[j], s[i] })
		}
		want := slices.Clone(s)
		slices.Sort(want)
		if i%2 == 0 {
			Strings(s)
		} else {
			sortKeyed(s)
		}
		if !slices.Equal(s, want) {
			t.Fatalf("got  %q\nwant %q", s, want)
		}
	}
}

func TestSmallAllocs(t *testing.T) {
	a := rand.Perm(maxRun)
	s := make([]int, maxRun)
	d := &data[int]{s: s, less: func(a, b int) (bool, error) { return a < b, nil }}
	if n := testing.AllocsPerRun(100, func() { copy(s, a); Func(s, d.less) }); n != 0 {
		t.Errorf("Func: %v allocations", n)
	}
	if n := testing.AllocsPerRun(100, func() { copy(s, a); Sort(d, len(s)) }); n != 0 {
		t.Errorf("Sort: %v allocations", n)
	}
}
