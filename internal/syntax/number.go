package syntax

import (
	"math"
	"strconv"

	"github.com/corrupt952/oboro/internal/num"
)

func parseNumber(s string, tick func()) (isInt bool, bits uint64, ok bool) {
	if len(s) > num.Long {
		i, f, kind := num.ParseLong(s, tick)
		if kind == 1 {
			return true, uint64(i), true
		}
		return false, math.Float64bits(f), kind == 2
	}
	if len(s) >= 2 && s[0] == '0' && s[1]|0x20 == 'x' {
		return parseHex(s)
	}
	i := 0
	var n uint64
	over := false
	for ; i < len(s) && lexClass[s[i]]&clDigit != 0; i++ {
		d := uint64(s[i] - '0')
		if n > (math.MaxInt64-d)/10 {
			over = true
		}
		n = n*10 + d
	}
	if i == len(s) {
		if i == 0 {
			return false, 0, false
		}
		if !over {
			return true, n, true
		}
	} else if !validFloat(s, i, i, 'e', clDigit) {
		return false, 0, false
	}
	f, _ := strconv.ParseFloat(s, 64)
	return false, math.Float64bits(f), true
}

func parseHex(s string) (isInt bool, bits uint64, ok bool) {
	i := 2
	var n uint64
	for ; i < len(s) && lexClass[s[i]]&clHex != 0; i++ {
		n = n<<4 | uint64(hexValue(s[i]))
	}
	if i == len(s) {
		return true, n, i > 2
	}
	if !validFloat(s, i, i-2, 'p', clHex) {
		return false, 0, false
	}
	hasExp := false
	for ; i < len(s); i++ {
		if s[i]|0x20 == 'p' {
			hasExp = true
			break
		}
	}
	if !hasExp {
		s += "p0" // Go requires an explicit exponent on hex floats.
	}
	f, _ := strconv.ParseFloat(s, 64)
	return false, math.Float64bits(f), true
}

func validFloat(s string, i, digits int, exp byte, class uint8) bool {
	if i < len(s) && s[i] == '.' {
		i++
		from := i
		for i < len(s) && lexClass[s[i]]&class != 0 {
			i++
		}
		digits += i - from
	}
	if digits == 0 {
		return false
	}
	if i < len(s) && s[i]|0x20 == exp {
		i++
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		from := i
		for i < len(s) && lexClass[s[i]]&clDigit != 0 {
			i++
		}
		if i == from {
			return false
		}
	}
	return i == len(s)
}

func hexValue(c byte) uint32 {
	if c <= '9' {
		return uint32(c - '0')
	}
	return uint32(c|0x20) - 'a' + 10
}
