// Package num implements Lua 5.5 number conversion, formatting and arithmetic.
package num

import (
	"math"
	"strconv"
	"strings"
)

const (
	two63 = 9223372036854775808.0
	two53 = int64(1) << 53
)

func isSpace(c byte) bool { return c == ' ' || c-'\t' < 5 }

func ParseNumber(s string) (i int64, f float64, kind int) {
	if n := len(s); n > 0 && n <= 18 {
		k := 0
		if s[0] == '-' {
			k = 1
		}
		var v int64
		for ; k < n; k++ {
			d := s[k] - '0'
			if d > 9 {
				return parseSlow(s)
			}
			v = v*10 + int64(d)
		}
		if s[0] == '-' {
			if n == 1 {
				return 0, 0, 0
			}
			v = -v
		}
		return v, 0, 1
	}
	return parseSlow(s)
}

func isDecimal(s string) bool {
	k, digits := 0, 0
	for ; k < len(s) && s[k]-'0' <= 9; k++ {
		digits++
	}
	if k < len(s) && s[k] == '.' {
		for k++; k < len(s) && s[k]-'0' <= 9; k++ {
			digits++
		}
	}
	if digits == 0 {
		return false
	}
	if k < len(s) && s[k]|0x20 == 'e' {
		if k++; k < len(s) && (s[k] == '+' || s[k] == '-') {
			k++
		}
		exp := k
		for ; k < len(s) && s[k]-'0' <= 9; k++ {
		}
		if k == exp {
			return false
		}
	}
	return k == len(s)
}

func hexVal(c byte) int {
	switch {
	case c-'0' < 10:
		return int(c - '0')
	case (c|0x20)-'a' < 6:
		return int((c|0x20)-'a') + 10
	}
	return -1
}

func parseSlow(s string) (int64, float64, int) {
	if len(s) > Long {
		return ParseLong(s, nil)
	}
	a, b := 0, len(s)
	for a < b && isSpace(s[a]) {
		a++
	}
	for b > a && isSpace(s[b-1]) {
		b--
	}
	s = s[a:b]
	if s == "" {
		return 0, 0, 0
	}
	p, neg := 0, false
	if s[0] == '-' || s[0] == '+' {
		neg = s[0] == '-'
		p = 1
	}
	hex := len(s) >= p+2 && s[p] == '0' && s[p+1]|0x20 == 'x'
	var v uint64
	ok := false
	if hex {
		k := p + 2
		for ; k < len(s); k++ {
			d := hexVal(s[k])
			if d < 0 {
				break
			}
			v = v<<4 | uint64(d)
		}
		ok = k == len(s) && k > p+2
	} else {
		limit := uint64(math.MaxInt64)
		if neg {
			limit++
		}
		k := p
		for ; k < len(s); k++ {
			d := uint64(s[k] - '0')
			if d > 9 || v > (limit-d)/10 {
				break
			}
			v = v*10 + d
		}
		ok = k == len(s) && k > p
	}
	if ok {
		if neg {
			v = -v
		}
		return int64(v), 0, 1
	}
	if !hex {
		if !isDecimal(s[p:]) { // avoid error allocation in ParseFloat for non-numeric strings
			return 0, 0, 0
		}
	} else {
		if strings.IndexByte(s, '_') >= 0 {
			return 0, 0, 0
		}
		if !strings.ContainsAny(s, "pP") {
			s += "p0"
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		if e, is := err.(*strconv.NumError); !is || e.Err != strconv.ErrRange {
			return 0, 0, 0
		}
	}
	return 0, f, 2
}

func AppendInt(dst []byte, i int64) []byte { return strconv.AppendInt(dst, i, 10) }

func AppendFloat(dst []byte, f float64) []byte {
	if f > -1e15 && f < 1e15 {
		if i := int64(f); float64(i) == f && (i != 0 || !math.Signbit(f)) {
			return append(strconv.AppendInt(dst, i, 10), '.', '0')
		}
	}
	return appendFloatSlow(dst, f)
}

func appendFloatSlow(dst []byte, f float64) []byte {
	if f != f || f > math.MaxFloat64 || f < -math.MaxFloat64 {
		if math.Signbit(f) {
			dst = append(dst, '-')
		}
		if f != f {
			return append(dst, "nan"...)
		}
		return append(dst, "inf"...)
	}
	n := len(dst)
	dst = strconv.AppendFloat(dst, f, 'g', 15, 64)
	if v, err := strconv.ParseFloat(string(dst[n:]), 64); err != nil || v != f {
		dst = strconv.AppendFloat(dst[:n], f, 'g', 17, 64)
	}
	for _, c := range dst[n:] {
		if c != '-' && c-'0' > 9 {
			return dst
		}
	}
	return append(dst, '.', '0')
}

func AppendFormat(dst []byte, flags string, width, prec int, verb byte, i int64, f float64) []byte {
	var left, plus, space, alt, zero bool
	for k := 0; k < len(flags); k++ {
		switch flags[k] {
		case '-':
			left = true
		case '+':
			plus = true
		case ' ':
			space = true
		case '#':
			alt = true
		case '0':
			zero = true
		}
	}
	var pbuf [4]byte
	prefix := pbuf[:0]
	var bbuf [128]byte
	body := bbuf[:0]
	sign := func(neg bool) {
		if neg {
			prefix = append(prefix, '-')
		} else if plus {
			prefix = append(prefix, '+')
		} else if space {
			prefix = append(prefix, ' ')
		}
	}
	switch verb {
	case 'c':
		body = append(body, byte(i))
		zero = false
	case 'd', 'i', 'u', 'x', 'X', 'o':
		u := uint64(i)
		base := 10
		switch verb {
		case 'd', 'i':
			sign(i < 0)
			if i < 0 {
				u = -u
			}
		case 'x', 'X':
			base = 16
			if alt && u != 0 {
				prefix = append(prefix, '0', verb)
			}
		case 'o':
			base = 8
		}
		var tmp [24]byte
		digits := strconv.AppendUint(tmp[:0], u, base)
		if prec == 0 && u == 0 {
			digits = digits[:0]
		}
		for k := len(digits); k < prec; k++ {
			body = append(body, '0')
		}
		body = append(body, digits...)
		if verb == 'o' && alt && (len(body) == 0 || body[0] != '0') {
			body = append(body[:0], append([]byte{'0'}, body...)...)
		}
		if verb == 'X' {
			upper(body)
		}
		if prec >= 0 {
			zero = false
		}
	default:
		sign(math.Signbit(f))
		f = math.Abs(f)
		up := verb >= 'A' && verb <= 'Z'
		if f != f || f > math.MaxFloat64 {
			if f != f {
				body = append(body, "nan"...)
			} else {
				body = append(body, "inf"...)
			}
			zero = false
		} else {
			switch verb | 0x20 {
			case 'a':
				prefix = append(prefix, '0', 'x')
				body = appendHex(body, f, prec, alt)
			case 'e', 'f':
				p := prec
				if p < 0 {
					p = 6
				}
				body = strconv.AppendFloat(body, f, verb|0x20, p, 64)
				if alt && p == 0 {
					body = addPoint(body)
				}
			case 'g':
				body = appendG(body, f, prec, alt)
			}
		}
		if up {
			upper(body)
			upper(prefix)
		}
	}
	pad := width - len(prefix) - len(body)
	if !left && !zero {
		for ; pad > 0; pad-- {
			dst = append(dst, ' ')
		}
	}
	dst = append(dst, prefix...)
	if !left && zero {
		for ; pad > 0; pad-- {
			dst = append(dst, '0')
		}
	}
	dst = append(dst, body...)
	for ; pad > 0; pad-- {
		dst = append(dst, ' ')
	}
	return dst
}

func upper(b []byte) {
	for k, c := range b {
		if c >= 'a' && c <= 'z' {
			b[k] = c - 32
		}
	}
}

func addPoint(b []byte) []byte {
	k := 0
	for k < len(b) && b[k] != 'e' && b[k] != 'p' {
		k++
	}
	b = append(b, 0)
	copy(b[k+1:], b[k:])
	b[k] = '.'
	return b
}

func appendG(b []byte, f float64, prec int, alt bool) []byte {
	p := prec
	if p < 0 {
		p = 6
	} else if p == 0 {
		p = 1
	}
	var tmp [128]byte
	e := strconv.AppendFloat(tmp[:0], f, 'e', p-1, 64)
	k := len(e) - 1
	for e[k] != 'e' {
		k--
	}
	x, _ := strconv.Atoi(string(e[k+1:]))
	var m, exp []byte
	if x < p && x >= -4 {
		m = strconv.AppendFloat(b, f, 'f', p-1-x, 64)
	} else {
		m = append(b, e[:k]...)
		exp = e[k:]
	}
	point := false
	for _, c := range m {
		if c == '.' {
			point = true
		}
	}
	if alt {
		if !point {
			m = append(m, '.')
		}
	} else if point {
		for m[len(m)-1] == '0' {
			m = m[:len(m)-1]
		}
		if m[len(m)-1] == '.' {
			m = m[:len(m)-1]
		}
	}
	return append(m, exp...)
}

func appendHex(b []byte, f float64, prec int, alt bool) []byte {
	bits := math.Float64bits(f)
	exp := int(bits >> 52 & 0x7ff)
	m := bits & (1<<52 - 1)
	lead := uint64(1)
	switch {
	case exp == 0 && m == 0:
		lead, exp = 0, 0
	case exp == 0:
		lead, exp = 0, -1022
	default:
		exp -= 1023
	}
	nd := 13
	if prec >= 0 && prec < 13 {
		shift := uint(4 * (13 - prec))
		v := lead<<52 | m
		rem := v & (1<<shift - 1)
		half := uint64(1) << (shift - 1)
		v >>= shift
		if rem > half || rem == half && v&1 == 1 {
			v++
		}
		v <<= shift
		lead, m, nd = v>>52, v&(1<<52-1), prec
	} else if prec < 0 {
		for nd > 0 && m>>(4*uint(13-nd))&15 == 0 {
			nd--
		}
	}
	b = append(b, byte('0'+lead))
	if nd > 0 || prec > 0 || alt {
		b = append(b, '.')
	}
	for k := 0; k < nd; k++ {
		b = append(b, "0123456789abcdef"[m>>(48-4*uint(k))&15])
	}
	for k := 13; k < prec; k++ {
		b = append(b, '0')
	}
	b = append(b, 'p')
	if exp >= 0 {
		b = append(b, '+')
	}
	return strconv.AppendInt(b, int64(exp), 10)
}
