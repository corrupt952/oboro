package sortx

import "math/bits"

const (
	maxRun     = 16
	minGallop  = 7
	MaxIndexed = 1 << 24
)

type merger[T any] struct {
	less func(a, b T) (bool, error)
	tmp  []T
	soon func(a, b T)
}

func (m *merger[T]) sort(s []T) error {
	type run struct{ start, power int }
	var buf [32]run
	stack := buf[:0]
	least := minRun(len(s))
	start := 0
	end, err := m.run(s, least)
	if err != nil {
		return err
	}
	for end < len(s) {
		n, err := m.run(s[end:], least)
		if err != nil {
			return err
		}
		p := power(start, end, end+n, len(s))
		for len(stack) > 0 && stack[len(stack)-1].power > p {
			left := stack[len(stack)-1].start
			stack = stack[:len(stack)-1]
			if err := m.merge(s[left:end], start-left, len(s)/2); err != nil {
				return err
			}
			start = left
		}
		stack = append(stack, run{start, p})
		start, end = end, end+n
	}
	for i := len(stack) - 1; i >= 0; i-- {
		left := stack[i].start
		if err := m.merge(s[left:], start-left, len(s)/2); err != nil {
			return err
		}
		start = left
	}
	return nil
}

func minRun(n int) int {
	shift := max(0, bits.Len(uint(n-1))-bits.Len(uint(maxRun-1)))
	return (n + 1<<shift - 1) >> shift
}

func power(a, b, c, n int) int {
	x, y := uint64(a)+uint64(b), uint64(b)+uint64(c)
	d := 2 * uint64(n)
	for p := 1; ; p++ {
		x, y = 2*x, 2*y
		if (x >= d) != (y >= d) {
			return p
		}
		if x >= d {
			x, y = x-d, y-d
		}
	}
}

func (m *merger[T]) run(s []T, least int) (int, error) {
	if len(s) < 2 {
		return len(s), nil
	}
	desc, err := m.less(s[1], s[0])
	if err != nil {
		return 0, err
	}
	n, broken := 2, false
	for n < len(s) {
		lt, err := m.less(s[n], s[n-1])
		if err != nil {
			return 0, err
		}
		if broken = lt != desc; broken {
			break
		}
		n++
	}
	lo, hi := 0, n-1
	if desc {
		if n > 3 {
			lt, err := m.less(s[0], s[n-1])
			if err != nil {
				return 0, err
			}
			if lt {
				return 0, ErrInvalidOrder
			}
		}
		for i, j := 0, n-1; i < j; i, j = i+1, j-1 {
			s[i], s[j] = s[j], s[i]
		}
		lo, hi = 1, n
	}
	if !broken {
		lo, hi = 0, n
	}
	for ; n < least && n < len(s); n++ {
		x := s[n]
		for lo < hi {
			mid := int(uint(lo+hi) >> 1)
			lt, err := m.less(x, s[mid])
			if err != nil {
				return 0, err
			}
			if lt {
				hi = mid
			} else {
				lo = mid + 1
			}
		}
		copy(s[lo+1:n+1], s[lo:n])
		s[lo] = x
		lo, hi = 0, n+1
	}
	return n, nil
}

func (m *merger[T]) merge(s []T, mid, room int) error {
	lt, err := m.less(s[mid], s[mid-1])
	if err != nil || !lt {
		return err
	}
	if m.tmp == nil {
		m.tmp = make([]T, room)
	}
	if mid <= len(s)-mid {
		return m.mergeLow(s, mid, m.tmp[:mid])
	}
	return m.mergeHigh(s, mid, m.tmp[:len(s)-mid])
}

func (m *merger[T]) mergeLow(s []T, mid int, tmp []T) error {
	copy(tmp, s)
	k, i, j := 0, 0, mid
	defer func() { copy(s[k:j], tmp[i:]) }()
	left := func() { s[k] = tmp[i]; k++; i++ }
	right := func() { s[k] = s[j]; k++; j++ }

	wins := 0
	for i < len(tmp) && j < len(s) {
		if m.soon != nil && i+2 < len(tmp) && j+2 < len(s) {
			m.soon(s[j+2], tmp[i+2])
		}
		lt, err := m.less(s[j], tmp[i])
		if err != nil {
			return err
		}
		if lt {
			right()
			wins = max(wins, 0) + 1
		} else {
			left()
			wins = min(wins, 0) - 1
		}
		if wins == minGallop {
			n, err := gallop(len(s)-j, func(n int) (bool, error) { return m.less(s[j+n], tmp[i]) })
			if err != nil {
				return err
			}
			copy(s[k:], s[j:j+n])
			k, j, wins = k+n, j+n, 0
			left()
		} else if wins == -minGallop && i < len(tmp) {
			n, err := gallop(len(tmp)-i, func(n int) (bool, error) { return not(m.less(s[j], tmp[i+n])) })
			if err != nil {
				return err
			}
			copy(s[k:], tmp[i:i+n])
			k, i, wins = k+n, i+n, 0
			right()
		}
	}
	return nil
}

func (m *merger[T]) mergeHigh(s []T, mid int, tmp []T) error {
	copy(tmp, s[mid:])
	k, i, j := len(s), len(tmp), mid
	defer func() { copy(s[j:k], tmp[:i]) }()
	left := func() { k--; j--; s[k] = s[j] }
	right := func() { k--; i--; s[k] = tmp[i] }

	wins := 0
	for i > 0 && j > 0 {
		if m.soon != nil && i > 2 && j > 2 {
			m.soon(tmp[i-3], s[j-3])
		}
		lt, err := m.less(tmp[i-1], s[j-1])
		if err != nil {
			return err
		}
		if lt {
			left()
			wins = max(wins, 0) + 1
		} else {
			right()
			wins = min(wins, 0) - 1
		}
		if wins == minGallop {
			n, err := gallop(j, func(n int) (bool, error) { return m.less(tmp[i-1], s[j-1-n]) })
			if err != nil {
				return err
			}
			copy(s[k-n:], s[j-n:j])
			k, j, wins = k-n, j-n, 0
			right()
		} else if wins == -minGallop && i > 0 {
			n, err := gallop(i, func(n int) (bool, error) { return not(m.less(tmp[i-1-n], s[j-1])) })
			if err != nil {
				return err
			}
			copy(s[k-n:], tmp[i-n:i])
			k, i, wins = k-n, i-n, 0
			left()
		}
	}
	return nil
}

func not(b bool, err error) (bool, error) { return !b, err }

func gallop(n int, ok func(int) (bool, error)) (int, error) {
	lo, hi := 0, n
	for step := 1; lo+step <= n; step *= 2 {
		yes, err := ok(lo + step - 1)
		if err != nil {
			return 0, err
		}
		if !yes {
			hi = lo + step - 1
			break
		}
		lo += step
	}
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		yes, err := ok(mid)
		if err != nil {
			return 0, err
		}
		if yes {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo, nil
}
