package utf8x

import "math/bits"

var minCode = [7]uint32{2: 0x80, 3: 0x800, 4: 0x10000, 5: 0x200000, 6: 0x4000000}

func IsCont(b byte) bool { return b&0xC0 == 0x80 }

func AppendRune(dst []byte, code uint32) []byte {
	if code < 0x80 {
		return append(dst, byte(code))
	}
	n := 2
	for n < 6 && code >= minCode[n+1] {
		n++
	}
	shift := uint(6 * (n - 1))
	dst = append(dst, byte(0xFF)<<(8-n)|byte(code>>shift))
	for shift > 0 {
		shift -= 6
		dst = append(dst, 0x80|byte(code>>shift)&0x3F)
	}
	return dst
}

func Decode(s string, i int, strict bool) (code uint32, size int, ok bool) {
	if uint(i) < uint(len(s)) && s[i] < 0x80 {
		return uint32(s[i]), 1, true
	}
	return decodeMulti(s, i, strict)
}

func decodeMulti(s string, i int, strict bool) (code uint32, size int, ok bool) {
	if uint(i) >= uint(len(s)) {
		return 0, 0, false
	}
	s = s[i:]
	c := s[0]
	if 0xC2 <= c && c < 0xE0 && len(s) >= 2 && IsCont(s[1]) {
		return uint32(c&0x1F)<<6 | uint32(s[1]&0x3F), 2, true
	}
	if 0xE0 < c && c < 0xF0 && c != 0xED && len(s) >= 3 && IsCont(s[1]) && IsCont(s[2]) {
		return uint32(c&0x0F)<<12 | uint32(s[1]&0x3F)<<6 | uint32(s[2]&0x3F), 3, true
	}
	size = bits.LeadingZeros8(^c)
	if size < 2 || size > 6 || size > len(s) {
		return 0, 0, false
	}
	code = uint32(c & (0x7F >> size))
	for k := 1; k < size; k++ {
		b := s[k]
		if !IsCont(b) {
			return 0, 0, false
		}
		code = code<<6 | uint32(b&0x3F)
	}
	if code < minCode[size] ||
		strict && (code > maxUnicode || surrMin <= code && code <= surrMax) {
		return 0, 0, false
	}
	return code, size, true
}

func Len(s string, i, j int, strict bool) (n, bad int) {
	for i < j {
		if s[i] < 0x80 {
			for i+8 <= j && load64(s, i)&highBits == 0 {
				i += 8
				n += 8
			}
			for i < j && s[i] < 0x80 {
				i++
				n++
			}
			continue
		}
		_, size, ok := decodeMulti(s, i, strict)
		if !ok {
			return n, i
		}
		i += size
		n++
	}
	return n, -1
}

func Offset(s string, n int64, i int) (pos int, ok bool, err error) {
	return OffsetTick(s, n, i, nil)
}

func OffsetTick(s string, n int64, i int, tick func()) (pos int, ok bool, err error) {
	atCont := i < len(s) && IsCont(s[i])
	switch {
	case n == 0:
		if atCont {
			for steps := 0; i > 0 && IsCont(s[i]); {
				i--
				if tick != nil {
					steps++
					if steps >= 1<<20 {
						tick()
						steps = 0
					}
				}
			}
		}
		return i, true, nil
	case atCont:
		return 0, false, errCont
	case n > 0:
		pos, ok = forward(s, n-1, i, tick)
	default:
		pos, ok = backward(s, n, i, tick)
	}
	return pos, ok, nil
}

func forward(s string, n int64, i int, tick func()) (int, bool) {
	if n == 0 {
		return i, true
	}
	if n > int64(len(s)-i) {
		return 0, false
	}
	i++
	nextTick := i + 1<<20
	for i+8 <= len(s) {
		if tick != nil && i >= nextTick {
			tick()
			nextTick = i + 1<<20
		}
		c := starts(load64(s, i))
		if c >= n {
			break
		}
		n -= c
		i += 8
	}
	for ; i < len(s); i++ {
		if !IsCont(s[i]) {
			if n--; n == 0 {
				return i, true
			}
		}
	}
	return len(s), n == 1
}

func backward(s string, n int64, i int, tick func()) (int, bool) {
	if n < -int64(i) {
		return 0, false
	}
	nextTick := i - 1<<20
	for i > 8 {
		if tick != nil && i <= nextTick {
			tick()
			nextTick = i - 1<<20
		}
		c := starts(load64(s, i-8))
		if n+c >= 0 {
			break
		}
		n += c
		i -= 8
	}
	for i > 0 {
		i--
		if i == 0 || !IsCont(s[i]) {
			if n++; n == 0 {
				return i, true
			}
		}
	}
	return 0, false
}

func Next(s string, i int, strict bool) (pos int, code uint32, done bool, err error) {
	return NextTick(s, i, strict, nil)
}

func NextTick(s string, i int, strict bool, tick func()) (pos int, code uint32, done bool, err error) {
	if p := uint(i + 1); p < uint(len(s)) && s[p] < 0x80 && p+1 < uint(len(s)) && s[p+1] < 0x80 {
		return int(p), uint32(s[p]), false, nil
	}
	return nextSlow(s, i, strict, tick)
}

func nextSlow(s string, i int, strict bool, tick func()) (pos int, code uint32, done bool, err error) {
	if i < -1 || i >= len(s) {
		return 0, 0, true, nil
	}
	pos = i + 1
	if i >= 0 {
		for steps := 0; pos < len(s) && IsCont(s[pos]); {
			pos++
			if tick != nil {
				steps++
				if steps >= 1<<20 {
					tick()
					steps = 0
				}
			}
		}
	}
	if pos >= len(s) {
		return 0, 0, true, nil
	}
	code, size := uint32(s[pos]), 1
	if code >= 0x80 {
		var ok bool
		if code, size, ok = decodeMulti(s, pos, strict); !ok {
			return 0, 0, false, errInvalid
		}
	}
	if end := pos + size; end < len(s) && IsCont(s[end]) {
		return 0, 0, false, errInvalid
	}
	return pos, code, false, nil
}

const highBits = 0x8080808080808080

func load64(s string, i int) uint64 {
	b := s[i : i+8]
	return uint64(b[0]) | uint64(b[1])<<8 | uint64(b[2])<<16 | uint64(b[3])<<24 |
		uint64(b[4])<<32 | uint64(b[5])<<40 | uint64(b[6])<<48 | uint64(b[7])<<56
}

func starts(w uint64) int64 {
	return int64(8 - bits.OnesCount64(w&^(w<<1)&highBits))
}
