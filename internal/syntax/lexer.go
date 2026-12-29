package syntax

import (
	"math"
	"strconv"
	"strings"
)

type token uint8

const (
	tEOF token = iota
	tName
	tString
	tInt
	tFloat

	tAnd
	tBreak
	tDo
	tElse
	tElseif
	tEnd
	tFalse
	tFor
	tFunction
	tGoto
	tIf
	tIn
	tLocal
	tNil
	tNot
	tOr
	tRepeat
	tReturn
	tThen
	tTrue
	tUntil
	tWhile

	tPlus
	tMinus
	tStar
	tSlash
	tDSlash
	tPercent
	tCaret
	tHash
	tAmp
	tTilde
	tPipe
	tShl
	tShr
	tEq
	tNe
	tLe
	tGe
	tLt
	tGt
	tAssign
	tLParen
	tRParen
	tLBrace
	tRBrace
	tLBracket
	tRBracket
	tDColon
	tSemi
	tColon
	tComma
	tDot
	tConcat
	tEllipsis

	tOther
)

var tokenText = [...]string{
	tEOF: "<eof>", tName: "<name>", tString: "<string>", tInt: "<integer>", tFloat: "<number>",
	tAnd: "and", tBreak: "break", tDo: "do", tElse: "else", tElseif: "elseif", tEnd: "end",
	tFalse: "false", tFor: "for", tFunction: "function", tGoto: "goto", tIf: "if", tIn: "in",
	tLocal: "local", tNil: "nil", tNot: "not", tOr: "or", tRepeat: "repeat", tReturn: "return",
	tThen: "then", tTrue: "true", tUntil: "until", tWhile: "while",
	tPlus: "+", tMinus: "-", tStar: "*", tSlash: "/", tDSlash: "//", tPercent: "%", tCaret: "^",
	tHash: "#", tAmp: "&", tTilde: "~", tPipe: "|", tShl: "<<", tShr: ">>", tEq: "==", tNe: "~=",
	tLe: "<=", tGe: ">=", tLt: "<", tGt: ">", tAssign: "=", tLParen: "(", tRParen: ")",
	tLBrace: "{", tRBrace: "}", tLBracket: "[", tRBracket: "]", tDColon: "::", tSemi: ";",
	tColon: ":", tComma: ",", tDot: ".", tConcat: "..", tEllipsis: "...",
	tOther: "<other>",
}

func (t token) text() string { return tokenText[t] }

const (
	clAlpha uint8 = 1 << iota
	clDigit
	clHex
	clBlank
	clNewline
	clStrStop
	clLongStop
)

var lexClass = func() (t [256]uint8) {
	for c := '0'; c <= '9'; c++ {
		t[c] |= clDigit | clHex
	}
	for c := 'a'; c <= 'z'; c++ {
		t[c] |= clAlpha
		t[c-'a'+'A'] |= clAlpha
	}
	for c := 'a'; c <= 'f'; c++ {
		t[c] |= clHex
		t[c-'a'+'A'] |= clHex
	}
	t['_'] |= clAlpha
	for _, c := range " \t\v\f" {
		t[c] |= clBlank
	}
	for _, c := range "\n\r" {
		t[c] |= clNewline
	}
	for _, c := range "\n\r\\\"'" {
		t[c] |= clStrStop
	}
	for _, c := range "\n\r]" {
		t[c] |= clLongStop
	}
	return t
}()

var lexSingle = func() (t [256]token) {
	for i := range t {
		t[i] = tOther
	}
	for _, k := range []token{tPlus, tStar, tPercent, tCaret, tHash, tAmp, tPipe,
		tLParen, tRParen, tLBrace, tRBrace, tRBracket, tSemi, tComma} {
		t[tokenText[k][0]] = k
	}
	return t
}()

type lexer struct {
	tok      token
	line     int32
	lastLine int32
	str      StrID
	num      uint64

	lexStart, lexEnd int
	lexPos           int
	lexSrc           string
	lexIn            *interner
	lexChunk         string
	lexBuf           []byte
	lexHasAhead      bool
	lexAhead         lexSaved
	lexMore          *Input
	lexTick          func()
	lexMem           func()
	lexLook          int
}

const lexPart = 1 << 14

//go:noinline
func (l *lexer) lexPass(pos int) {
	l.lexLook = pos + lexPart
	if l.lexTick != nil {
		l.lexTick()
	}
	if l.lexMem != nil {
		l.lexMem()
	}
}

func (l *lexer) lexUntil(pos int, stop uint8) int {
	src := l.lexSrc
	for {
		end := min(len(src), max(l.lexLook, pos))
		for pos < end && lexClass[src[pos]]&stop == 0 {
			pos++
		}
		if pos < end || end == len(src) {
			return pos
		}
		l.lexPass(pos)
	}
}

type lexSaved struct {
	tok        token
	line       int32
	str        StrID
	num        uint64
	start, end int
}

func (l *lexer) init(chunk, src string, in *interner) {
	*l = lexer{line: 1, lastLine: 1, lexSrc: src, lexIn: in, lexChunk: chunk, lexBuf: l.lexBuf[:0], lexLook: math.MaxInt}
}

func (l *lexer) next() {
	l.lastLine = l.line
	if l.lexHasAhead {
		l.lexHasAhead = false
		l.lexRestore(&l.lexAhead)
		return
	}
	l.lexRead()
}

func (l *lexer) peek() token {
	if !l.lexHasAhead {
		cur := l.lexSave()
		l.lexRead()
		l.lexAhead = l.lexSave()
		l.lexRestore(&cur)
		l.lexHasAhead = true
	}
	return l.lexAhead.tok
}

func (l *lexer) lexSave() lexSaved {
	return lexSaved{l.tok, l.line, l.str, l.num, l.lexStart, l.lexEnd}
}

func (l *lexer) lexRestore(s *lexSaved) {
	l.tok, l.line, l.str, l.num, l.lexStart, l.lexEnd = s.tok, s.line, s.str, s.num, s.start, s.end
}

func (l *lexer) fail(msg string) {
	switch l.tok {
	case tEOF:
		l.lexFailEOF(msg)
	case tString:
		open := l.lexSrc[l.lexStart : l.lexStart+1]
		end := open
		if open == "[" {
			n := l.lexLevel(l.lexStart)
			open = l.lexSrc[l.lexStart : l.lexStart+n+2]
			end = "]" + open[1:n+1] + "]"
		}
		l.lexFailNear(msg, open+l.lexIn.strings[l.str]+end)
	case tOther:
		c := l.lexSrc[l.lexStart]
		switch {
		case c == 0: // PUC-Rio Lua omits 'near' for byte 0
			l.failPlain(l.line, msg)
		case c < ' ' || c > '~':
			l.lexFailNear(msg, `<\`+strconv.Itoa(int(c))+`>`)
		}
		l.lexFailNear(msg, string(rune(c)))
	case tName, tInt, tFloat:
		l.lexFailNear(msg, l.lexSrc[l.lexStart:l.lexEnd])
	default:
		l.lexFailNear(msg, l.tok.text())
	}
}

func (l *lexer) failPlain(line int32, msg string) {
	panic(&Error{Chunk: l.lexChunk, Line: int(line), Msg: msg})
}

func (l *lexer) lexFailEOF(msg string) {
	panic(&Error{Chunk: l.lexChunk, Line: int(l.line), Msg: msg + " near <eof>", EOF: true})
}

func (l *lexer) lexFailNear(msg, near string) {
	size := len(near)
	if i := strings.IndexByte(near, 0); i >= 0 {
		near = near[:i] // PUC-Rio Lua treats 'near' as a C string
	}
	panic(&Error{Chunk: l.lexChunk, Line: int(l.line), Msg: msg + " near '" + near + "'", near: size})
}

func (l *lexer) lexRead() {
	if l.lexMore == nil {
		l.lexScan()
		return
	}
	l.lexReadMore()
}

const lexExact = 1 << 12

func (l *lexer) lexReadMore() {
	in, pos, line := l.lexMore, l.lexPos, l.line
	for !in.Done {
		err := l.lexTry(pos, line)
		if err == nil && l.tok != tEOF && l.lexEnd < len(l.lexSrc) {
			return
		}
		if err != nil && !err.EOF {
			// Re-try without the last byte to check whether lookahead was already sufficient.
			src := l.lexSrc
			l.lexSrc = src[:len(src)-1]
			cut := l.lexTry(pos, line)
			l.lexSrc = src
			if cut != nil && *cut == *err || strings.HasPrefix(err.Msg, "unfinished string") {
				panic(err)
			}
		}
		n := 1
		if long := len(l.lexSrc) - pos; long > lexExact {
			n = long / 4
		}
		l.lexSrc = in.fill(n)
		if l.lexMem != nil {
			l.lexMem()
		}
	}
	l.lexMore = nil
	l.lexPos, l.line = pos, line
	l.lexScan()
}

func (l *lexer) lexTry(pos int, line int32) (err *Error) {
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(*Error)
			if !ok {
				panic(r)
			}
			err = e
		}
	}()
	l.lexPos, l.line = pos, line
	l.lexScan()
	return nil
}

func (l *lexer) lexScan() {
	src := l.lexSrc
	pos := l.lexPos
	for pos < len(src) {
		if pos >= l.lexLook {
			l.lexPass(pos)
		}
		c := src[pos]
		cl := lexClass[c]
		if cl&clBlank != 0 {
			pos++
			continue
		}
		if cl&clNewline != 0 {
			pos = l.lexNewline(pos)
			continue
		}
		start := pos
		l.lexStart = start
		pos++
		if cl&clAlpha != 0 {
			for pos < len(src) && lexClass[src[pos]]&(clAlpha|clDigit) != 0 {
				pos++
			}
			l.lexPos, l.lexEnd = pos, pos
			l.str, l.tok = l.lexIn.addName(src[start:pos])
			return
		}
		if cl&clDigit != 0 {
			l.lexNumber(start)
			return
		}
		var d byte
		if pos < len(src) {
			d = src[pos]
		}
		var t token
		switch c {
		case '"', '\'':
			l.lexString(start, c)
			return
		case '-':
			if d == '-' {
				pos = l.lexComment(pos + 1)
				continue
			}
			t = tMinus
		case '[':
			if d == '[' || d == '=' {
				n := l.lexLevel(start)
				if n < 0 {
					l.lexFailNear("invalid long string delimiter", src[start:start-n])
				}
				s, end := l.lexLong(start+n+2, n, "string")
				l.lexPos, l.lexEnd = end, end
				l.str, l.tok = l.lexIn.add(s), tString
				return
			}
			t = tLBracket
		case '=':
			t = tAssign
			if d == '=' {
				t = tEq
				pos++
			}
		case '<':
			t = tLt
			if d == '=' {
				t = tLe
				pos++
			} else if d == '<' {
				t = tShl
				pos++
			}
		case '>':
			t = tGt
			if d == '=' {
				t = tGe
				pos++
			} else if d == '>' {
				t = tShr
				pos++
			}
		case '/':
			t = tSlash
			if d == '/' {
				t = tDSlash
				pos++
			}
		case '~':
			t = tTilde
			if d == '=' {
				t = tNe
				pos++
			}
		case ':':
			t = tColon
			if d == ':' {
				t = tDColon
				pos++
			}
		case '.':
			t = tDot
			if d == '.' {
				t = tConcat
				pos++
				if pos < len(src) && src[pos] == '.' {
					t = tEllipsis
					pos++
				}
			} else if lexClass[d]&clDigit != 0 {
				l.lexNumber(start)
				return
			}
		default:
			t = lexSingle[c]
		}
		l.tok = t
		l.lexPos, l.lexEnd = pos, pos
		return
	}
	l.lexPos, l.lexStart, l.lexEnd = pos, pos, pos
	l.tok = tEOF
}

func (l *lexer) lexNewline(pos int) int {
	c := l.lexSrc[pos]
	pos++
	if pos < len(l.lexSrc) && c^l.lexSrc[pos] == '\n'^'\r' {
		pos++
	}
	l.line++
	return pos
}

func (l *lexer) lexLevel(pos int) int {
	i := pos + 1
	for i < len(l.lexSrc) && l.lexSrc[i] == '=' {
		i++
	}
	if i < len(l.lexSrc) && l.lexSrc[i] == '[' {
		return i - pos - 1
	}
	return pos - i
}

func (l *lexer) lexComment(pos int) int {
	src := l.lexSrc
	if pos < len(src) && src[pos] == '[' {
		if n := l.lexLevel(pos); n >= 0 {
			_, pos = l.lexLong(pos+n+2, n, "comment")
			return pos
		}
	}
	return l.lexUntil(pos, clNewline)
}

func (l *lexer) lexLong(pos, level int, what string) (string, int) {
	src := l.lexSrc
	startLine := l.line
	if pos < len(src) && lexClass[src[pos]]&clNewline != 0 {
		pos = l.lexNewline(pos)
	}
	from := pos
	hasCR := false
	for pos < len(src) {
		switch src[pos] {
		case ']':
			i := pos + 1
			for i < len(src) && src[i] == '=' {
				i++
			}
			if i-pos-1 == level && i < len(src) && src[i] == ']' {
				s := src[from:pos]
				if hasCR && what == "string" {
					s = lexNormalize(s)
				}
				return s, i + 1
			}
			pos = i
		case '\n', '\r':
			next := l.lexNewline(pos)
			hasCR = hasCR || src[pos] == '\r' || next-pos == 2
			pos = next
		default:
			pos = l.lexUntil(pos+1, clLongStop)
		}
	}
	l.lexFailEOF("unfinished long " + what + " (starting at line " + strconv.Itoa(int(startLine)) + ")")
	return "", 0
}

func lexNormalize(s string) string {
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if lexClass[c]&clNewline != 0 {
			if i+1 < len(s) && c^s[i+1] == '\n'^'\r' {
				i++
			}
			c = '\n'
		}
		b = append(b, c)
	}
	return string(b)
}

func (l *lexer) lexNumber(start int) {
	src := l.lexSrc
	pos := start
	var n uint64
	for end := min(len(src), start+19); pos < end && lexClass[src[pos]]&clDigit != 0; {
		n = n*10 + uint64(src[pos]-'0')
		pos++
	}
	if pos-start <= 18 && (pos == len(src) || src[pos] != '.' && lexClass[src[pos]]&clAlpha == 0) {
		l.tok, l.num = tInt, n
		l.lexPos, l.lexEnd = pos, pos
		return
	}
	exp := byte('e')
	pos = start
	if src[pos] == '.' {
		pos++ // PUC-Rio Lua treats 'x' in '.0x' as hex prefix and includes trailing chars in the error token
	}
	if src[pos] == '0' && pos+1 < len(src) && src[pos+1]|0x20 == 'x' {
		exp = 'p'
		pos += 2
	}
	for pos < len(src) {
		if pos >= l.lexLook {
			l.lexPass(pos)
		}
		c := src[pos]
		if c|0x20 == exp {
			pos++
			if pos < len(src) && (src[pos] == '+' || src[pos] == '-') {
				pos++
			}
		} else if c == '.' || lexClass[c]&clHex != 0 {
			pos++
		} else {
			break
		}
	}
	if pos < len(src) && lexClass[src[pos]]&clAlpha != 0 {
		pos++
	}
	isInt, bits, ok := parseNumber(src[start:pos], l.lexTick)
	if !ok {
		l.lexFailNear("malformed number", src[start:pos])
	}
	l.tok, l.num = tFloat, bits
	if isInt {
		l.tok = tInt
	}
	l.lexPos, l.lexEnd = pos, pos
}

func (l *lexer) lexString(start int, quote byte) {
	src := l.lexSrc
	pos := start + 1
	for {
		pos = l.lexUntil(pos, clStrStop)
		if pos >= len(src) {
			l.lexFailEOF("unfinished string")
		}
		c := src[pos]
		if c == quote {
			l.str, l.tok = l.lexIn.add(src[start+1:pos]), tString
			l.lexPos, l.lexEnd = pos+1, pos+1
			return
		}
		if c == '\\' {
			break
		}
		if lexClass[c]&clNewline != 0 {
			l.lexFailNear("unfinished string", src[start:pos])
		}
		pos++
	}

	buf := append(l.lexBuf[:0], src[start:pos]...)
	for {
		from := pos
		pos = l.lexUntil(pos, clStrStop)
		buf = append(buf, src[from:pos]...)
		if pos >= len(src) {
			l.lexFailEOF("unfinished string")
		}
		c := src[pos]
		switch {
		case c == quote:
			l.lexBuf = buf
			l.str, l.tok = l.lexIn.add(string(buf[1:])), tString
			l.lexPos, l.lexEnd = pos+1, pos+1
			return
		case c == '\\':
			buf, pos = l.lexEscape(buf, pos)
		case lexClass[c]&clNewline != 0:
			l.lexFailNear("unfinished string", string(buf))
		default:
			buf = append(buf, c)
			pos++
		}
	}
}

func (l *lexer) lexEscape(buf []byte, pos int) ([]byte, int) {
	src := l.lexSrc
	esc := pos
	pos++
	if pos >= len(src) {
		l.lexFailEOF("unfinished string")
	}
	c := src[pos]
	switch c {
	case 'a':
		c = '\a'
	case 'b':
		c = '\b'
	case 'f':
		c = '\f'
	case 'n':
		c = '\n'
	case 'r':
		c = '\r'
	case 't':
		c = '\t'
	case 'v':
		c = '\v'
	case '\\', '"', '\'':
	case '\n', '\r':
		return append(buf, '\n'), l.lexNewline(pos)
	case 'x':
		var v uint32
		for range 2 {
			pos++
			if !l.lexIsHex(pos) {
				l.lexFailEscape("hexadecimal digit expected", buf, esc, pos)
			}
			v = v<<4 | hexValue(src[pos])
		}
		c = byte(v)
	case 'z':
		pos++
		for pos < len(src) {
			if cl := lexClass[src[pos]]; cl&clBlank != 0 {
				pos++
			} else if cl&clNewline != 0 {
				pos = l.lexNewline(pos)
			} else {
				break
			}
		}
		return buf, pos
	case 'u':
		pos++
		if pos >= len(src) || src[pos] != '{' {
			l.lexFailEscape("missing '{'", buf, esc, pos)
		}
		pos++
		if !l.lexIsHex(pos) {
			l.lexFailEscape("hexadecimal digit expected", buf, esc, pos)
		}
		var v uint32
		for ; l.lexIsHex(pos); pos++ {
			if v > 0x7FFFFFFF>>4 {
				l.lexFailEscape("UTF-8 value too large", buf, esc, pos)
			}
			v = v<<4 | hexValue(src[pos])
		}
		if pos >= len(src) || src[pos] != '}' {
			l.lexFailEscape("missing '}'", buf, esc, pos)
		}
		return lexAppendUTF8(buf, v), pos + 1
	default:
		if lexClass[c]&clDigit == 0 {
			l.lexFailEscape("invalid escape sequence", buf, esc, pos)
		}
		v := 0
		for end := pos + 3; pos < end && pos < len(src) && lexClass[src[pos]]&clDigit != 0; pos++ {
			v = v*10 + int(src[pos]-'0')
		}
		if v > 255 {
			l.lexFailEscape("decimal escape too large", buf, esc, pos)
		}
		return append(buf, byte(v)), pos
	}
	return append(buf, c), pos + 1
}

func (l *lexer) lexIsHex(pos int) bool {
	return pos < len(l.lexSrc) && lexClass[l.lexSrc[pos]]&clHex != 0
}

func (l *lexer) lexFailEscape(msg string, buf []byte, esc, pos int) {
	l.lexFailNear(msg, string(buf)+l.lexSrc[esc:min(pos+1, len(l.lexSrc))])
}

func lexAppendUTF8(buf []byte, v uint32) []byte {
	if v < 0x80 {
		return append(buf, byte(v))
	}
	n := 2
	for limit := uint32(1 << 11); n < 6 && v >= limit; limit <<= 5 {
		n++
	}
	buf = append(buf, byte(0xFF<<(8-n))|byte(v>>(6*(n-1))))
	for i := n - 2; i >= 0; i-- {
		buf = append(buf, byte(v>>(6*i))&0x3F|0x80)
	}
	return buf
}
