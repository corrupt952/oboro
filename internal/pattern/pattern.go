// Package pattern implements Lua 5.5 pattern matching.
package pattern

import (
	"strconv"
	"strings"
	"sync"
)

const MaxCaptures = 32

const maxDepth = 200

const (
	CapUnfinished = -1
	CapPosition   = -2
)

type Capture struct{ Init, Len int }

type Set [256]bool

const (
	opEnd uint8 = iota
	opLit
	opSet
	opStar
	opLazy
	opOpt
	opOpen
	opPos
	opClose
	opEOS
	opBal
	opFront
	opBack
	opErr
)

type item struct {
	op   uint8
	idx  uint8
	min  uint8
	only bool
	any  bool
	not1 bool
	x, y byte
	set  *Set
	next *Set
	lit  string
}

type Program struct {
	items  []item
	Anchor bool
	NCap   int
	first  *Set
	pre    string
	must   string
}

type Matcher struct {
	Src       string
	Prog      *Program
	Level     int
	Err       string
	depth     int
	nextStart int
	Cap       [MaxCaptures]Capture

	Fuel int
	Out  func(used int) bool
}

const (
	Chunk   = 1 << 14
	Stopped = "stopped"
	part    = 1 << 16
)

func (m *Matcher) spend(n int) bool {
	m.Fuel -= n
	return m.Fuel < 0 && m.refuel()
}

//go:noinline
func (m *Matcher) refuel() bool {
	if m.Out != nil && m.Out(Chunk-m.Fuel) {
		m.Err = Stopped
		return true
	}
	m.Fuel = Chunk
	return false
}

func (m *Matcher) skip(s int, set *Set, want bool) (e int, ok bool) {
	src := m.Src
	for {
		from := s
		end := s + min(len(src)-s, part)
		for s < end && set[src[s]] == want {
			s++
		}
		if m.Fuel -= (s - from) >> 3; s < end || end == len(src) {
			return s, true
		}
		if m.spend(0) {
			return s, false
		}
	}
}

func (m *Matcher) index(s int, lit string) (k int, ok bool) {
	src, from := m.Src, s
	for len(src)-s > 64*part {
		if k = strings.Index(src[s:s+min(len(src)-s, 32*part+len(lit)-1)], lit); k >= 0 {
			return s - from + k, true
		}
		if s += 32 * part; m.spend(32 * part >> 6) {
			return -1, false
		}
	}
	if k = strings.Index(src[s:], lit); k >= 0 {
		k += s - from
	}
	return k, true
}

var (
	anySet    Set
	byteStr   string
	classSets [256]*Set
	byteSets  [256]Set
)

var setup sync.Once

func initSets() {
	var all [256]byte
	for i := range anySet {
		anySet[i] = true
		all[i] = byte(i)
		byteSets[i][i] = true
	}
	byteStr = string(all[:])
	def := func(l byte, f func(c int) bool) {
		s, n := new(Set), new(Set)
		for i := range s {
			s[i] = f(i)
			n[i] = !s[i]
		}
		classSets[l], classSets[l-32] = s, n
	}
	in := func(c, a, b int) bool { return a <= c && c <= b }
	alpha := func(c int) bool { return in(c|32, 'a', 'z') }
	digit := func(c int) bool { return in(c, '0', '9') }
	def('a', alpha)
	def('c', func(c int) bool { return c < 32 || c == 127 })
	def('d', digit)
	def('g', func(c int) bool { return in(c, 33, 126) })
	def('l', func(c int) bool { return in(c, 'a', 'z') })
	def('p', func(c int) bool { return in(c, 33, 126) && !alpha(c) && !digit(c) })
	def('s', func(c int) bool { return c == ' ' || in(c, 9, 13) })
	def('u', func(c int) bool { return in(c, 'A', 'Z') })
	def('w', func(c int) bool { return alpha(c) || digit(c) })
	def('x', func(c int) bool { return digit(c) || in(c|32, 'a', 'f') })
	def('z', func(c int) bool { return c == 0 })
}

func IsSpecial(p string) bool {
	for i := 0; i < len(p); i++ {
		switch p[i] {
		case '^', '$', '*', '+', '?', '.', '(', '[', '%', '-':
			return true
		}
	}
	return false
}

func escaped(c byte) *Set {
	if s := classSets[c]; s != nil {
		return s
	}
	return &byteSets[c]
}

func parseSet(p string, i int, tick func()) (*Set, int, string) {
	const missing = "malformed pattern (missing ']')"
	i++
	neg := i < len(p) && p[i] == '^'
	if neg {
		i++
	}
	end := i
	for {
		if end >= len(p) {
			return nil, 0, missing
		}
		if p[end] == '%' {
			end++
		}
		end++
		if end >= len(p) {
			return nil, 0, missing
		}
		if p[end] == ']' {
			break
		}
	}
	s := new(Set)
	look := i + tickItems
	for i < end {
		if i >= look {
			look = i + tickItems
			tick()
		}
		switch {
		case p[i] == '%':
			for b, ok := range escaped(p[i+1]) {
				if ok {
					s[b] = true
				}
			}
			i += 2
		case i+2 < end && p[i+1] == '-':
			for b := int(p[i]); b <= int(p[i+2]); b++ {
				s[b] = true
			}
			i += 3
		default:
			s[p[i]] = true
			i++
		}
	}
	if neg {
		for b := range s {
			s[b] = !s[b]
		}
	}
	return s, end + 1, ""
}

func Compile(p string, anchors bool) *Program { return CompileTick(p, anchors, func() {}) }

const tickItems = 1 << 12

func CompileTick(p string, anchors bool, tick func()) *Program {
	setup.Do(initSets)
	pr := &Program{}
	i := 0
	if anchors && len(p) > 0 && p[0] == '^' {
		pr.Anchor = true
		i = 1
	}
	items := make([]item, 0, 8)
	var open [MaxCaptures]bool
	fail := func(msg string) { items = append(items, item{op: opErr, lit: msg}) }
	var lit []byte
	flush := func() {
		if len(lit) > 0 {
			items = append(items, item{op: opLit, lit: string(lit), x: lit[0]})
			lit = lit[:0]
		}
	}
	look := tickItems
loop:
	for {
		if i >= look {
			look = i + tickItems
			tick()
		}
		if i >= len(p) {
			flush()
			items = append(items, item{op: opEnd})
			break
		}
		var set *Set
		c := p[i]
		isLit := false
		switch c {
		case '(':
			flush()
			if pr.NCap >= MaxCaptures {
				fail("too many captures")
				break loop
			}
			if i+1 < len(p) && p[i+1] == ')' {
				items = append(items, item{op: opPos, idx: uint8(pr.NCap)})
				i += 2
			} else {
				items = append(items, item{op: opOpen, idx: uint8(pr.NCap)})
				open[pr.NCap] = true
				i++
			}
			pr.NCap++
			continue
		case ')':
			flush()
			l := pr.NCap - 1
			for l >= 0 && !open[l] {
				l--
			}
			if l < 0 {
				fail("invalid pattern capture")
				break loop
			}
			open[l] = false
			items = append(items, item{op: opClose, idx: uint8(l)})
			i++
			continue
		case '$':
			if i+1 == len(p) {
				flush()
				items = append(items, item{op: opEOS})
				i++
				continue
			}
			set, isLit = &byteSets[c], true
			i++
		case '.':
			set = &anySet
			i++
		case '[':
			var msg string
			var n int
			set, n, msg = parseSet(p, i, tick)
			if msg != "" {
				flush()
				fail(msg)
				break loop
			}
			i = n
		case '%':
			if i+1 >= len(p) {
				flush()
				fail("malformed pattern (ends with '%')")
				break loop
			}
			c = p[i+1]
			switch {
			case c == 'b':
				flush()
				if i+3 >= len(p) {
					fail("malformed pattern (missing arguments to '%b')")
					break loop
				}
				items = append(items, item{op: opBal, x: p[i+2], y: p[i+3]})
				i += 4
				continue
			case c == 'f':
				flush()
				if i+2 >= len(p) || p[i+2] != '[' {
					fail("missing '[' after '%f' in pattern")
					break loop
				}
				s, n, msg := parseSet(p, i+2, tick)
				if msg != "" {
					fail(msg)
					break loop
				}
				items = append(items, item{op: opFront, set: s})
				i = n
				continue
			case '0' <= c && c <= '9':
				flush()
				l := int(c) - '1'
				if l < 0 || l >= pr.NCap || open[l] {
					fail("invalid capture index %" + strconv.Itoa(l+1))
					break loop
				}
				items = append(items, item{op: opBack, idx: uint8(l)})
				i += 2
				continue
			}
			set = escaped(c)
			isLit = classSets[c] == nil
			i += 2
		default:
			set, isLit = &byteSets[c], true
			i++
		}
		it := item{op: opSet, set: set}
		if i < len(p) {
			switch p[i] {
			case '*':
				it.op = opStar
			case '+':
				it.op, it.min = opStar, 1
			case '-':
				it.op = opLazy
			case '?':
				it.op = opOpt
			}
		}
		if it.op == opSet {
			if isLit {
				lit = append(lit, c)
				continue
			}
		} else {
			i++
		}
		flush()
		n := 0
		for b, ok := range set {
			if ok {
				n++
			} else {
				it.x = byte(b)
			}
		}
		it.any, it.not1 = n == 256, n == 255
		items = append(items, it)
	}
	pr.items = items
	pr.analyse(tick)
	return pr
}

func (pr *Program) analyse(tick func()) {
	var next *Set
	var longest string
	nothing := false
	for i := len(pr.items) - 1; i >= 0; i-- {
		if i%tickItems == tickItems-1 {
			tick()
		}
		it := &pr.items[i]
		switch it.op {
		case opStar, opLazy, opOpt:
			if it.op != opOpt {
				pr.must = longest
			}
			it.next = next
			if it.op != opLazy && nothing {
				it.only = true
			} else if next != nil {
				it.only = true
				for b := range next {
					if next[b] && it.set[b] {
						it.only = false
						break
					}
				}
			}
			next, nothing = nil, false
			if it.min == 1 {
				next = it.set
			}
		case opOpen, opPos, opClose:
		case opLit, opBal:
			if it.op == opLit && len(it.lit) > len(longest) {
				longest = it.lit
			}
			next, nothing = &byteSets[it.x], false
		case opSet:
			next, nothing = it.set, false
		case opEnd, opEOS:
			next, nothing = nil, true
		default:
			next, nothing = nil, false
		}
	}
	if pr.items[len(pr.items)-1].op != opEnd || len(pr.items) > maxDepth {
		pr.must = ""
	} else if len(pr.must) > 256 {
		pr.must = pr.must[:256]
	}
	if next != nil && next != &anySet {
		pr.first = next
	}
	for i := range pr.items {
		switch pr.items[i].op {
		case opOpen, opPos, opClose:
			continue
		case opLit:
			pr.pre = pr.items[i].lit
		}
		break
	}
}

func (m *Matcher) hasLiteral(s int, lit string) bool {
	for s < len(m.Src) {
		n := min(len(m.Src)-s, part)
		end := s + min(len(m.Src)-s, n+len(lit)-1)
		if i := strings.Index(m.Src[s:end], lit); i >= 0 {
			return !m.spend((i + len(lit)) >> 6)
		}
		if m.spend(n >> 6) {
			return false
		}
		s += n
	}
	return false
}

func (m *Matcher) Find(init int) (int, int) {
	pr := m.Prog
	m.Level = pr.NCap
	if m.spend(0) {
		return -1, -1
	}
	if pr.Anchor {
		m.Fuel--
		if e := m.Match(init); e >= 0 {
			return init, e
		}
		return -1, -1
	}
	src := m.Src
	if pr.must != "" && len(src)-init >= 1024 && !m.hasLiteral(init, pr.must) {
		return -1, -1
	}
	long := len(pr.items) >> 6
	for s := init; s <= len(src); s = m.nextStart {
		from := s
		if pr.pre != "" {
			k, ok := m.index(s, pr.pre)
			if k < 0 {
				if !ok {
					break
				}
				m.Fuel -= (len(src) - s) >> 6
				return -1, -1
			}
			s += k
		} else if f := pr.first; f != nil {
			for lim := min(len(src), s+64); s < lim && !f[src[s]]; {
				s++
			}
			if s < len(src) && !f[src[s]] {
				var ok bool
				if s, ok = m.skip(s, f, false); !ok {
					break
				}
				from = s
			}
			if s >= len(src) {
				m.Fuel -= (s - from) >> 3
				return -1, -1
			}
		}
		m.nextStart = s + 1
		if e := m.run(0, s); e >= 0 {
			m.Fuel -= 1 + long + (s-from)>>3
			return s, e
		}
		if m.Err != "" || m.spend(1+long+(s-from)>>3) {
			break
		}
	}
	return -1, -1
}

func (m *Matcher) Match(si int) int {
	m.Level = m.Prog.NCap
	m.depth = 0
	return m.run(0, si)
}

func (m *Matcher) fail(msg string) int {
	m.Err = msg
	return -1
}

func (m *Matcher) run(pc, s int) int {
	src := m.Src
	items := m.Prog.items
	for ; pc < len(items); pc++ {
		it := &items[pc]
		switch it.op {
		case opEnd:
			return s
		case opLit:
			l := it.lit
			if len(src)-s < len(l) || src[s] != l[0] {
				return -1
			}
			m.Fuel -= len(l) >> 6
			if src[s:s+len(l)] != l {
				return -1
			}
			s += len(l)
		case opSet:
			if s >= len(src) || !it.set[src[s]] {
				return -1
			}
			s++
		case opStar:
			e, paid := s, 0
			if it.any {
				e = len(src)
			} else {
				set := it.set
				lim := len(src)
				if it.not1 && lim-e > 24 {
					lim = e + 24
				}
				if !it.not1 && lim-e > part {
					lim = e + part
				}
				for e < lim && set[src[e]] {
					e++
				}
				if e == lim && e < len(src) {
					var ok bool
					if it.not1 {
						var k int
						if k, ok = m.index(e, byteStr[it.x:][:1]); k >= 0 {
							e += k
						} else {
							e = len(src)
						}
					} else {
						e, ok = m.skip(lim, set, true)
						paid = e - lim
					}
					if !ok {
						return -1
					}
				}
			}
			if !it.any || !it.only {
				m.Fuel -= (e - s - paid) >> 3
			}
			low := s + int(it.min)
			if e < low {
				return -1
			}
			if it.only {
				if pc == 0 && e > s {
					m.nextStart = e
				}
				s = e
				continue
			}
			if m.depth >= maxDepth {
				return m.fail("pattern too complex")
			}
			m.depth++
			stop := e - part
			for ; e >= low; e-- {
				if n := it.next; n != nil && (e >= len(src) || !n[src[e]]) {
					if e <= stop {
						if stop -= part; m.spend(part >> 6) {
							break
						}
					}
					continue
				}
				if r := m.run(pc+1, e); r >= 0 || m.Err != "" {
					m.depth--
					return r
				}
				if m.spend(1 + (len(items)-pc)>>6) {
					break
				}
			}
			m.depth--
			return -1
		case opLazy:
			set, n := it.set, it.next
			if n != nil {
				if it.only {
					var ok bool
					if s, ok = m.skip(s, set, true); !ok {
						return -1
					}
					continue
				}
				if m.depth >= maxDepth {
					return m.fail("pattern too complex")
				}
				m.depth++
				from := s
				for ; s < len(src); s++ {
					if s-from == part {
						if from = s; m.spend(part >> 3) {
							break
						}
					}
					if n[src[s]] {
						if r := m.run(pc+1, s); r >= 0 || m.Err != "" {
							m.depth--
							return r
						}
						if m.spend(1 + (len(items)-pc)>>6) {
							break
						}
					}
					if !set[src[s]] {
						break
					}
				}
				m.Fuel -= (s - from) >> 3
				m.depth--
				return -1
			}
			if m.depth >= maxDepth {
				return m.fail("pattern too complex")
			}
			m.depth++
			for {
				if r := m.run(pc+1, s); r >= 0 || m.Err != "" {
					m.depth--
					return r
				}
				if s >= len(src) || !set[src[s]] || m.spend(1+(len(items)-pc)>>6) {
					m.depth--
					return -1
				}
				s++
			}
		case opOpt:
			if s < len(src) && it.set[src[s]] {
				if !it.only {
					if m.depth >= maxDepth {
						return m.fail("pattern too complex")
					}
					m.depth++
					r := m.run(pc+1, s+1)
					m.depth--
					if r >= 0 || m.Err != "" {
						return r
					}
					if m.spend(1 + (len(items)-pc)>>6) {
						return -1
					}
					continue
				}
				s++
			}
		case opOpen:
			m.Cap[it.idx] = Capture{s, CapUnfinished}
		case opPos:
			m.Cap[it.idx] = Capture{s, CapPosition}
		case opClose:
			c := &m.Cap[it.idx]
			c.Len = s - c.Init
		case opEOS:
			if s != len(src) {
				return -1
			}
		case opBal:
			if s >= len(src) || src[s] != it.x {
				return -1
			}
			depth, from := 1, s
			for s++; ; s++ {
				if s-from == part {
					if from = s; m.spend(part >> 3) {
						return -1
					}
				}
				if s >= len(src) {
					m.Fuel -= (s - from) >> 3
					return -1
				}
				// The closing byte wins when both are the same.
				if c := src[s]; c == it.y {
					if depth--; depth == 0 {
						break
					}
				} else if c == it.x {
					depth++
				}
			}
			s++
			m.Fuel -= (s - from) >> 3
		case opFront:
			var before, after byte
			if s > 0 {
				before = src[s-1]
			}
			if s < len(src) {
				after = src[s]
			}
			if it.set[before] || !it.set[after] {
				return -1
			}
		case opBack:
			c := m.Cap[it.idx]
			m.Fuel -= max(c.Len, 0) >> 6
			if c.Len < 0 || len(src)-s < c.Len || src[s:s+c.Len] != src[c.Init:c.Init+c.Len] {
				return -1
			}
			s += c.Len
		case opErr:
			return m.fail(it.lit)
		}
	}
	return s
}
