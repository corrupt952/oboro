package oboro

import "github.com/corrupt952/oboro/internal/utf8x"

func openUTF8(L *Thread) { L.setGlobal("utf8", mkTable(copyLib(shared().utf8))) }

func utf8Lib(L *Thread) *Table {
	strict := mkGoFn("for iterator", func(L *Thread) int { return utfNext(L, true) })
	lax := mkGoFn("for iterator", func(L *Thread) int { return utfNext(L, false) })
	t := L.newLib([]libFn{
		{"char", utfChar}, {"codepoint", utfCodepoint}, {"len", utfLen}, {"offset", utfOffset},
		{"codes", func(L *Thread) int {
			s := L.checkStr(1)
			if s != "" && utf8x.IsCont(s[0]) {
				L.argError(1, "invalid UTF-8 code")
			}
			it, v := strict, L.arg(1)
			if !L.arg(2).falsy() {
				it = lax
			}
			if !v.isStr() {
				v = mkStr(s)
			}
			L.push(it)
			L.push(v)
			L.push(mkInt(0))
			return 3
		}},
	})
	t.setStr(L, L.g.intern("charpattern"), mkStr(utf8x.CharPattern))
	t.getStr(L.g.intern("len")).gfn().multi = multiUtf8Len
	return t
}

func utfNext(L *Thread, strict bool) int {
	s := L.checkStr(1)
	i, ok := L.toInteger(L.arg(2))
	if !ok {
		i = 0 // Lua does not validate the control variable
	}
	if i < 0 || i > int64(len(s)) {
		return 0
	}
	// Position 0 starts, except that a stray first byte is skipped there.
	if i != 0 || s == "" || !utf8x.IsCont(s[0]) {
		i--
	}
	var tick func()
	if len(s)-int(i) >= 1<<20 {
		tick = func() { L.work(1 << 14) }
	}
	pos, code, done, err := utf8x.NextTick(s, int(i), strict, tick)
	if done {
		L.g.charge(len(s) - int(i))
	}
	if err != nil {
		L.errorf("%s", err.Error())
	}
	if done {
		return 0
	}
	L.push(mkInt(int64(pos) + 1))
	L.push(mkInt(int64(code)))
	return 2
}

func utfPos(pos int64, n int) int64 {
	if pos >= 0 {
		return pos
	}
	if pos < -int64(n) {
		return 0
	}
	return int64(n) + pos + 1
}

func utfChar(L *Thread) int {
	var buf [64]byte
	b := buf[:0]
	L.g.charge(16 * L.nargs())
	for i, n := 1, L.nargs(); i <= n; i++ {
		c := L.checkInt(i)
		if uint64(c) > utf8x.MaxCode {
			L.argError(i, "value out of range")
		}
		b = utf8x.AppendRune(b, uint32(c))
	}
	L.pushStr(string(b))
	return 1
}

func utfCodepoint(L *Thread) int {
	s := L.checkStr(1)
	L.g.charge(len(s))
	i := utfPos(L.optInt(2, 1), len(s))
	j := utfPos(L.optInt(3, i), len(s))
	strict := L.arg(4).falsy()
	if i < 1 {
		L.argError(2, "out of bounds")
	}
	if j > int64(len(s)) {
		L.argError(3, "out of bounds")
	}
	if i > j {
		return 0
	}
	L.tabRoom(uint64(j-i)+1, "stack overflow (string slice too long)")
	n := 0
	for p := int(i - 1); p < int(j); n++ {
		code, size, ok := utf8x.Decode(s, p, strict)
		if !ok {
			L.errorf("invalid UTF-8 code")
		}
		L.push(mkInt(int64(code)))
		p += size
	}
	return n
}

func utfLen(L *Thread) int {
	s := L.checkStr(1)
	L.g.charge(len(s))
	i := utfPos(L.optInt(2, 1), len(s))
	j := utfPos(L.optInt(3, -1), len(s))
	if i < 1 || i-1 > int64(len(s)) {
		L.argError(2, "initial position out of bounds")
	}
	if j > int64(len(s)) {
		L.argError(3, "final position out of bounds")
	}
	n, bad, strict := 0, -1, L.arg(4).falsy()
	for p := int(i - 1); p < int(j) && bad < 0; {
		end := int(j)
		if end-p > scanPart {
			L.work(0)
			for end = p + scanPart; end > p && utf8x.IsCont(s[end]); end-- {
			}
			if end == p {
				end = int(j)
			}
		}
		var k int
		k, bad = utf8x.Len(s, p, end, strict)
		n += k
		p = end
	}
	if bad >= 0 {
		L.push(Nil)
		L.push(mkInt(int64(bad) + 1))
		return 2
	}
	L.push(mkInt(int64(n)))
	return 1
}

func utfOffset(L *Thread) int {
	s := L.checkStr(1)
	L.g.charge(len(s))
	if len(s) >= chargeMin {
		L.work(0)
	}
	n := L.checkInt(2)
	d := int64(1)
	if n < 0 {
		d = int64(len(s)) + 1
	}
	i := utfPos(L.optInt(3, d), len(s))
	if i < 1 || i-1 > int64(len(s)) {
		L.argError(3, "position out of bounds")
	}
	var tick func()
	if len(s) >= 1<<20 {
		tick = func() { L.work(0) }
	}
	pos, ok, err := utf8x.OffsetTick(s, n, int(i-1), tick)
	if err != nil {
		L.errorf("%s", err.Error())
	}
	if !ok {
		L.push(Nil)
		return 1
	}
	end := pos
	if end < len(s) {
		for steps := 0; end+1 < len(s) && utf8x.IsCont(s[end+1]); {
			end++
			if steps++; steps >= 1<<20 {
				L.work(0)
				steps = 0
			}
		}
	}
	L.push(mkInt(int64(pos) + 1))
	L.push(mkInt(int64(end) + 1))
	return 2
}
