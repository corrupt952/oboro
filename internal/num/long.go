package num

import (
	"math"
	"strconv"
)

const Long = 780 // strconv.ParseFloat misplaces the decimal point past 800 digits or 5-digit exponents (golang/go#82118)

const longTick = 1 << 20

func ParseLong(s string, tick func()) (int64, float64, int) {
	// Double rounding boundaries need at most 767 decimal or 14 hex digits plus a sticky digit.
	look := longTick
	if tick == nil {
		look = math.MaxInt
	}
	pass := func(k int) {
		if tick != nil {
			look = k + longTick
			tick()
		}
	}
	a, b := 0, len(s)
	for ; a < b && isSpace(s[a]); a++ {
		if a >= look {
			pass(a)
		}
	}
	for ; b > a && isSpace(s[b-1]); b-- {
		if b%longTick == 0 {
			pass(a)
		}
	}
	s = s[a:b]
	look = min(look, longTick)
	if tick == nil {
		look = math.MaxInt
	}
	if s == "" {
		return 0, 0, 0
	}
	buf := make([]byte, 0, Long+32)
	k, neg := 0, false
	if s[0] == '-' || s[0] == '+' {
		neg = s[0] == '-'
		k = 1
	}
	if neg {
		buf = append(buf, '-')
	}
	base, keep, mark, limit := 10, Long, byte('e'), uint64(math.MaxInt64)
	if neg {
		limit++
	}
	if len(s) >= k+2 && s[k] == '0' && s[k+1]|0x20 == 'x' {
		k += 2
		buf = append(buf, "0x"...)
		base, keep, mark = 16, 40, 'p'
	}
	head := len(buf)
	var (
		v                         uint64
		over, seen, point, sticky bool
		dp                        int64
	)
	for ; k < len(s); k++ {
		if k >= look {
			pass(k)
		}
		c := s[k]
		if c == '.' && !point {
			point = true
			continue
		}
		d := hexVal(c)
		if d < 0 || d >= base {
			break
		}
		seen = true
		if base == 16 {
			v = v<<4 | uint64(d)
		} else if !over {
			if over = v > (limit-uint64(d))/10; !over {
				v = v*10 + uint64(d)
			}
		}
		if d == 0 && len(buf) == head {
			if point {
				dp--
			}
			continue
		}
		if !point {
			dp++
		}
		if len(buf)-head < keep {
			buf = append(buf, c)
		} else if d != 0 {
			sticky = true
		}
	}
	if !seen {
		return 0, 0, 0
	}
	if k == len(s) && !point && !over {
		if neg {
			v = -v
		}
		return int64(v), 0, 1
	}
	var e int64
	if k < len(s) {
		if s[k]|0x20 != mark {
			return 0, 0, 0
		}
		k++
		sign := int64(1)
		if k < len(s) && (s[k] == '+' || s[k] == '-') {
			if s[k] == '-' {
				sign = -1
			}
			k++
		}
		if k == len(s) {
			return 0, 0, 0
		}
		for ; k < len(s); k++ {
			if k >= look {
				pass(k)
			}
			d := s[k] - '0'
			if d > 9 {
				return 0, 0, 0
			}
			if e < 1<<55 {
				e = e*10 + int64(d)
			}
		}
		e *= sign
	}
	if len(buf) == head {
		if neg {
			return 0, math.Copysign(0, -1), 2
		}
		return 0, 0, 2
	}
	if sticky {
		buf = append(buf, '1')
	}
	dp -= int64(len(buf) - head)
	if base == 16 {
		dp *= 4
	}
	const far = 50000
	buf = append(buf, mark)
	buf = strconv.AppendInt(buf, max(-far, min(far, dp+e)), 10)
	f, _ := strconv.ParseFloat(string(buf), 64)
	return 0, f, 2
}
