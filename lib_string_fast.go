package oboro

import (
	"strconv"
	"strings"

	"github.com/corrupt952/oboro/internal/pattern"
)

func fastInt(r *Value, i int32) (int64, bool) {
	v := fastArg(r, i)
	return int64(v.n), v.isInt()
}

func (sl *strLib) fastSub(r *Value, n int32) bool {
	if n < 2 || n > 3 || !fastArg(r, 1).isStr() {
		return false
	}
	s := fastArg(r, 1).str()
	i, ok := fastInt(r, 2)
	j := int64(-1)
	if ok && n == 3 {
		j, ok = fastInt(r, 3)
	}
	if !ok {
		return false
	}
	a, b := startPos(i, len(s)), endPos(j, len(s))
	switch {
	case a > b:
		putStr(r, &noBytes)
	case a == b:
		putStr(r, &oneByte[s[a-1]])
	case b-a+1 == len(s):
		*r = *fastArg(r, 1)
	default:
		*r = sl.substr(s, a-1, b)
	}
	return true
}

func (sl *strLib) fastByte(r *Value, n int32) bool {
	if n < 1 || n > 2 || !fastArg(r, 1).isStr() {
		return false
	}
	s := fastArg(r, 1).str()
	i := int64(1)
	if n == 2 {
		var ok bool
		if i, ok = fastInt(r, 2); !ok {
			return false
		}
		if i < 0 {
			i += int64(len(s)) + 1
		}
	}
	if uint64(i-1) >= uint64(len(s)) {
		return false
	}
	putI(r, int64(s[i-1]))
	return true
}

func (sl *strLib) fastChar(r *Value, n int32) bool {
	tmp := &sl.tmp
	if n < 1 || int(n) > len(tmp) {
		return false
	}
	for i := int32(0); i < n; i++ {
		c, ok := fastInt(r, i+1)
		if !ok || uint64(c) > 255 {
			return false
		}
		tmp[i] = byte(c)
	}
	*r = sl.short(tmp[:n])
	return true
}

func fastLen(r *Value, n int32) bool {
	if n < 1 || !fastArg(r, 1).isStr() {
		return false
	}
	putI(r, int64(len(fastArg(r, 1).str())))
	return true
}

func (sl *strLib) fastRep(r *Value, n int32) bool {
	if n != 2 || !fastArg(r, 1).isStr() {
		return false
	}
	s := fastArg(r, 1).str()
	k, ok := fastInt(r, 2)
	if !ok || k > strInline || len(s) > strInline || int(k)*len(s) > strInline {
		return false
	}
	if k <= 0 || len(s) == 0 {
		putStr(r, &noBytes)
		return true
	}
	if k == 1 {
		*r = *fastArg(r, 1)
		return true
	}
	tmp := &sl.tmp
	b := tmp[:0]
	for ; k > 0; k-- {
		b = append(b, s...)
	}
	*r = sl.short(b)
	return true
}

func (sl *strLib) fastLower(r *Value, n int32) bool { return n >= 1 && sl.fastCase(r, 'A') }
func (sl *strLib) fastUpper(r *Value, n int32) bool { return n >= 1 && sl.fastCase(r, 'a') }

func (sl *strLib) fastCase(r *Value, lo byte) bool {
	v := fastArg(r, 1)
	if !v.isStr() {
		return false
	}
	s := v.str()
	if len(s) > strInline {
		return false
	}
	k := 0
	for k < len(s) && s[k]-lo >= 26 {
		k++
	}
	if k == len(s) {
		*r = *v
		return true
	}
	b := sl.tmp[:copy(sl.tmp[:], s)]
	for ; k < len(b); k++ {
		if b[k]-lo < 26 {
			b[k] ^= 32
		}
	}
	*r = sl.short(b)
	return true
}

func fastInit(r *Value, n int32) (s, p string, init int, ok bool) {
	if n < 2 || !fastArg(r, 1).isStr() || !fastArg(r, 2).isStr() {
		return
	}
	s, p = fastArg(r, 1).str(), fastArg(r, 2).str()
	if n >= 3 {
		i, isInt := fastInt(r, 3)
		if !isInt || i > int64(len(s))+1 {
			return
		}
		init = startPos(i, len(s)) - 1
	}
	return s, p, init, true
}

func (sl *strLib) fastMatch(r *Value, n int32) bool {
	s, p, init, ok := fastInit(r, n)
	if !ok {
		return false
	}
	if len(p) >= longPat {
		return false
	}
	pr := sl.prog(*fastArg(r, 2), p, true)
	if pr.NCap > 1 {
		return false
	}
	sc := sl.get()
	m := sl.begin(sc, s, pr)
	a, b := m.Find(init)
	ok = m.Err == ""
	if ok {
		switch {
		case a < 0:
			*r = Nil
		case m.Level == 0:
			*r = sl.substr(s, a, b)
		case m.Cap[0].Len >= 0:
			c := m.Cap[0]
			*r = sl.substr(s, c.Init, c.Init+c.Len)
		case m.Cap[0].Len == pattern.CapPosition:
			putI(r, int64(m.Cap[0].Init)+1)
		default:
			ok = false
		}
	}
	sl.put(sc)
	return ok
}

func (sl *strLib) openFast(L *Thread, t *Table) {
	t.getStr(L.g.intern("byte")).gfn().multi = multiByte
	t.getStr(L.g.intern("find")).gfn().multi = sl.multiFind
	t.getStr(L.g.intern("match")).gfn().multi = sl.multiMatch
	L.setFast(t, []fastEntry{
		{"sub", sl.fastSub}, {"byte", sl.fastByte}, {"char", sl.fastChar}, {"len", fastLen}, {"rep", sl.fastRep},
		{"format", sl.fastFormat}, {"lower", sl.fastLower}, {"upper", sl.fastUpper}, {"match", sl.fastMatch},
	})
}

func fastToNumber(r *Value, n int32) bool {
	if n < 1 || n > 2 {
		return false
	}
	v := fastArg(r, 1)
	base := int64(10)
	if n == 2 {
		var ok bool
		if base, ok = fastInt(r, 2); !ok || base < 2 || base > 36 {
			return false
		}
	} else if v.isNum() {
		*r = *v
		return true
	}
	if !v.isStr() {
		return false
	}
	s := v.str()
	if len(s)-1 >= 12 || s == "" { // 36^12 fits in 64 bits
		return false
	}
	x := int64(0)
	for i := 0; i < len(s); i++ {
		d := int64(s[i]) - '0'
		if d > 9 {
			if d = int64(s[i]|32) - 'a' + 10; d < 10 {
				return false
			}
		}
		if d < 0 || d >= base {
			return false
		}
		x = x*base + d
	}
	putI(r, x)
	return true
}

//go:noinline
func (sl *strLib) hasToString() bool {
	a, b := sl.mt[KString], sl.mt[KInt]
	return a != nil && a.getStr(sl.toStr).p != nil || b != nil && b.getStr(sl.toStr).p != nil
}

func (sl *strLib) fastFormat(r *Value, n int32) bool {
	if n < 1 || !fastArg(r, 1).isStr() {
		return false
	}
	if mt := sl.mt[KString]; (mt == nil || mt.marks&sl.toMark != 0 || sl.mt[KInt] != nil) && sl.hasToString() {
		return false
	}
	f := fastArg(r, 1).str()
	tmp := &sl.tmp
	b := tmp[:0]
	arg := int32(1)
	for {
		k := 0
		for k < len(f) && k < 4 && len(b) < len(tmp) && f[k] != '%' {
			b = append(b, f[k])
			k++
		}
		if k < len(f) && f[k] != '%' {
			f = f[k:]
			if k = strings.IndexByte(f, '%'); k < 0 {
				k = len(f)
			}
			if k > len(tmp)-len(b) {
				return false
			}
			b = append(b, f[:k]...)
		}
		if k == len(f) {
			break
		}
		f = f[k+1:]
		zero, width := false, 0
		if len(f) > 0 && f[0] == '0' {
			zero = true
			f = f[1:]
		}
		for k := 0; k < 2 && len(f) > 0 && f[0]-'0' <= 9; k++ {
			width = width*10 + int(f[0]-'0')
			f = f[1:]
		}
		if len(f) > 2 && f[0] == '.' && f[1]-'0' <= 9 && f[2] == 'f' {
			prec := int(f[1] - '0')
			f = f[3:]
			if arg++; arg > n {
				return false
			}
			x, ok := fastNum(fastArg(r, arg))
			if !ok || !(x > -1e15 && x < 1e15) || max(width, 32) > len(tmp)-len(b) {
				return false
			}
			var t [32]byte
			d := strconv.AppendFloat(t[:0], x, 'f', prec, 64)
			if width > len(d) {
				if zero && d[0] == '-' {
					return false
				}
				pad := byte(' ')
				if zero {
					pad = '0'
				}
				for w := width - len(d); w > 0; w-- {
					b = append(b, pad)
				}
			}
			b = append(b, d...)
			continue
		}
		if len(f) == 0 {
			return false
		}
		c := f[0]
		f = f[1:]
		if arg++; arg > n {
			return false
		}
		v := fastArg(r, arg)
		if c == 's' && !zero && width == 0 && v.isStr() {
			if s := v.str(); len(s) <= len(tmp)-len(b) {
				b = append(b, s...)
				continue
			}
			return false
		}
		if !v.isInt() {
			return false
		}
		x := v.n
		base := uint64(16)
		digits := "0123456789abcdef"
		switch c {
		case 'x':
		case 'X':
			digits = "0123456789ABCDEF"
		case 's':
			if zero || width != 0 {
				return false
			}
			base = 10
		case 'd':
			base = 10
		default:
			return false
		}
		neg := base == 10 && int64(x) < 0
		if neg {
			if width != 0 {
				return false
			}
			x = -x
		}
		var d [20]byte
		i := len(d)
		if base == 10 {
			for ; x >= 10; x /= 10 {
				i--
				d[i] = byte(x%10) + '0'
			}
		} else {
			for ; x >= 16; x >>= 4 {
				i--
				d[i] = digits[x&15]
			}
		}
		i--
		d[i] = digits[x]
		if max(width, 21) > len(tmp)-len(b) {
			return false
		}
		if neg {
			b = append(b, '-')
		}
		pad := byte(' ')
		if zero {
			pad = '0'
		}
		for w := width - (len(d) - i); w > 0; w-- {
			b = append(b, pad)
		}
		b = append(b, d[i:]...)
	}
	*r = sl.short(b)
	return true
}
