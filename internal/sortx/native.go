package sortx

import (
	"cmp"
	"math"
	"math/bits"
	"slices"
)

const (
	minRadix = 128
	minKeyed = 4096
)

func Ints(s []int64) { IntsTick(s, nil) }

func IntsTick(s []int64, tick func(n int)) {
	if len(s) < minRadix {
		slices.Sort(s)
	} else if !sortOrdered(s, tick) {
		radixSort(s, make([]int64, len(s)), tick)
	}
}

func Floats(s []float64) error { return FloatsTick(s, nil) }

func FloatsTick(s []float64, tick func(n int)) error {
	if len(s) < minRadix {
		slices.Sort(s)
		return nil
	}
	if sortOrdered(s, tick) {
		return nil
	}
	nans := 0
	for i, v := range s {
		if v != v {
			s[i], s[nans] = s[nans], v
			nans++
		}
	}
	if s = s[nans:]; len(s) == 0 {
		return nil
	}
	// The bits of a float order like an int, but the negative ones backwards.
	buf := make([]int64, 2*len(s))
	keys := buf[:len(s)]
	for i, v := range s {
		k := int64(math.Float64bits(v))
		keys[i] = k ^ k>>63&math.MaxInt64
	}
	radixSort(keys, buf[len(s):], tick)
	for i, k := range keys {
		s[i] = math.Float64frombits(uint64(k ^ k>>63&math.MaxInt64))
	}
	return nil
}

const tickEvery = 1 << 18

func sortOrdered[T cmp.Ordered](s []T, tick func(n int)) bool {
	span := func(i int, in func(a, b T) bool) int {
		for {
			from, end := i, i+min(len(s)-i, tickEvery)
			for i < end && in(s[i-1], s[i]) {
				i++
			}
			if i < end || end == len(s) {
				return i
			}
			if tick != nil {
				tick(i - from)
			}
		}
	}
	i := span(1, func(a, b T) bool { return a == b })
	if i == len(s) {
		return true
	}
	if s[i-1] < s[i] {
		return span(i, func(a, b T) bool { return a <= b }) == len(s)
	}
	if span(i, func(a, b T) bool { return a >= b }) < len(s) {
		return false
	}
	slices.Reverse(s)
	return true
}

func radixSort(s, tmp []int64, tick func(n int)) {
	var counts [8][256]int
	for _, v := range s {
		k := uint64(v) ^ 1<<63
		counts[0][byte(k)]++
		counts[1][byte(k>>8)]++
		counts[2][byte(k>>16)]++
		counts[3][byte(k>>24)]++
		counts[4][byte(k>>32)]++
		counts[5][byte(k>>40)]++
		counts[6][byte(k>>48)]++
		counts[7][byte(k>>56)]++
	}
	from, to := s, tmp
	first := uint64(s[0]) ^ 1<<63
	for d := range counts {
		count, shift := &counts[d], uint(8*d)
		if count[byte(first>>shift)] == len(s) {
			continue
		}
		pos := 0
		for i, c := range count {
			count[i] = pos
			pos += c
		}
		for rest := from; len(rest) > 0; {
			part := rest[:min(len(rest), tickEvery)]
			if rest = rest[len(part):]; tick != nil {
				tick(len(part))
			}
			for _, v := range part {
				digit := byte((uint64(v) ^ 1<<63) >> (shift & 63))
				to[count[digit]] = v
				count[digit]++
			}
		}
		from, to = to, from
	}
	if &from[0] != &s[0] {
		copy(s, from)
	}
}

func Strings(s []string) {
	if len(s) < minKeyed || sortOrdered(s, nil) {
		slices.Sort(s)
		return
	}
	sortKeyed(s)
}

func sortKeyed(s []string) {
	k := make([]keyed, len(s))
	for i, v := range s {
		k[i].s = v
	}
	sortTails(k, 0)
	for i := range k {
		s[i] = k[i].s
	}
}

type keyed struct {
	key uint64
	s   string
}

func sortTails(k []keyed, depth int) {
	if len(k) < 2 {
		return
	}
	first := k[0].s
	end := len(first)
	for i := range k {
		v := k[i].s
		end = min(end, len(v))
		if v[depth:end] != first[depth:end] {
			n := depth
			for v[n] == first[n] {
				n++
			}
			end = n
		}
	}
	depth = end
	for i := range k {
		k[i].key = prefix(k[i].s[depth:])
	}
	sortKeys(k, depth, 2*bits.Len(uint(len(k))))
}

func prefix(s string) uint64 {
	if len(s) >= 8 {
		return uint64(s[7]) | uint64(s[6])<<8 | uint64(s[5])<<16 | uint64(s[4])<<24 |
			uint64(s[3])<<32 | uint64(s[2])<<40 | uint64(s[1])<<48 | uint64(s[0])<<56
	}
	k := uint64(0)
	for i := range len(s) {
		k |= uint64(s[i]) << (56 - 8*i)
	}
	return k
}

func sortKeys(k []keyed, depth, limit int) {
	for len(k) > 12 {
		if limit--; limit < 0 {
			slices.SortFunc(k, func(a, b keyed) int { return cmp.Compare(a.s, b.s) })
			return
		}
		n := len(k)
		pivot := median(k[n/4].key, k[n/2].key, k[n-1-n/4].key)
		if n > 200 {
			pivot = median(pivot, median(k[0].key, k[n/8].key, k[3*n/8].key),
				median(k[5*n/8].key, k[7*n/8].key, k[n-1].key))
		}
		lt, i, gt := 0, 0, n
		for i < gt {
			switch key := k[i].key; {
			case key < pivot:
				k[lt], k[i] = k[i], k[lt]
				lt++
				i++
			case key > pivot:
				gt--
				k[i], k[gt] = k[gt], k[i]
			default:
				i++
			}
		}
		sortEqual(k[lt:gt], depth)
		if lt < n-gt {
			sortKeys(k[:lt], depth, limit)
			k = k[gt:]
		} else {
			sortKeys(k[gt:], depth, limit)
			k = k[:lt]
		}
	}
	for i := 1; i < len(k); i++ {
		x, j := k[i], i
		for ; j > 0 && (x.key < k[j-1].key || x.key == k[j-1].key && x.s < k[j-1].s); j-- {
			k[j] = k[j-1]
		}
		k[j] = x
	}
}

func median(a, b, c uint64) uint64 { return max(min(a, b), min(max(a, b), c)) }

func sortEqual(k []keyed, depth int) {
	if len(k) < 2 {
		return
	}
	ended := 0
	for i := range k {
		if len(k[i].s) <= depth+8 {
			k[ended], k[i] = k[i], k[ended]
			ended++
		}
	}
	slices.SortFunc(k[:ended], func(a, b keyed) int { return cmp.Compare(len(a.s), len(b.s)) })
	sortTails(k[ended:], depth+8)
}
