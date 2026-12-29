package oboro

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"weak"

	"github.com/corrupt952/oboro/internal/num"
	"github.com/corrupt952/oboro/internal/sys"
)

var stdinReader = sync.OnceValue(func() *bufio.Reader { return bufio.NewReader(os.Stdin) })

type stdoutWriter struct{ g *State }

func (w stdoutWriter) Write(p []byte) (int, error) { return w.g.stdout.Write(p) }

func flushStdout(g *State) error {
	if f, ok := g.stdout.(interface{ Flush() error }); ok {
		return f.Flush()
	}
	return nil
}

func stdoutFile(g *State) *os.File {
	switch w := g.stdout.(type) {
	case *os.File:
		return w
	case interface{ File() *os.File }:
		return w.File()
	}
	return nil
}

// childStdout passes real *os.File directly so child output is not lost if we exit first.
func childStdout(g *State) io.Writer {
	if f := stdoutFile(g); f != nil {
		return f
	}
	return stdoutWriter{g}
}

const (
	bufFull = iota
	bufLine
	bufNo
)

type luaFile struct {
	f      *os.File
	g      *State
	r      *bufio.Reader
	w      []byte
	mode   int
	size   int
	closed bool
	std    bool
	ro     bool
	cmd    *exec.Cmd
	seq    uint64
	ud     weak.Pointer[userdata]
}

type ioState struct {
	mu            sync.Mutex
	open          map[*luaFile]bool
	input, output Value
	meta          *Table
	std           []*userdata
	exposed       bool
	kids          sync.WaitGroup
	futile        time.Time
}

func (p *luaFile) flush() error {
	if p.f == nil {
		return flushStdout(p.g)
	}
	if len(p.w) == 0 {
		return nil
	}
	_, err := p.f.Write(p.w)
	p.w = p.w[:0]
	return err
}

func (p *luaFile) write(s string) error {
	if p.ro {
		if s == "" {
			return nil
		}
		return syscall.EBADF
	}
	if p.f == nil {
		_, err := io.WriteString(p.g.stdout, s)
		if err == nil && (p.mode == bufNo || p.mode == bufLine && strings.IndexByte(s, '\n') >= 0) {
			err = flushStdout(p.g)
		}
		return err
	}
	if p.r != nil && !p.std && p.cmd == nil {
		if n := p.r.Buffered(); n > 0 {
			_, _ = p.f.Seek(int64(-n), io.SeekCurrent)
		}
		p.r = nil
	}
	p.w = append(p.w, s...)
	if p.mode == bufNo || len(p.w) >= p.size || p.mode == bufLine && strings.IndexByte(s, '\n') >= 0 {
		return p.flush()
	}
	return nil
}

func (p *luaFile) reader() (*bufio.Reader, error) {
	if p.f == nil {
		return nil, syscall.EBADF
	}
	if err := p.flush(); err != nil {
		return nil, err
	}
	if p.r == nil {
		if p.f == os.Stdin {
			p.r = stdinReader()
		} else {
			p.r = bufio.NewReader(p.f)
		}
	}
	return p.r, nil
}

func (p *luaFile) close() error {
	err := p.flush()
	p.closed = true
	if e := p.f.Close(); err == nil && p.cmd == nil {
		err = e
	}
	return err
}

func ioGet(L *Thread) *ioState {
	v := L.g.registry.getStr(L.g.intern("_IOLIB"))
	if v.kind() != KUserdata {
		return nil
	}
	s, _ := v.ud().data.(*ioState)
	return s
}

func (L *Thread) flushFiles() {
	if s := ioGet(L); s != nil {
		s.mu.Lock()
		for p := range s.open {
			_ = p.flush()
		}
		s.mu.Unlock()
		if c := &L.g.ext().gc; c.closed && c.fin == nil {
			s.waitKids()
		}
	}
	_ = flushStdout(L.g)
}

func (s *ioState) waitKids() {
	var cmds []*luaFile
	s.mu.Lock()
	for p := range s.open {
		if p.cmd != nil {
			cmds = append(cmds, p)
			delete(s.open, p)
		}
	}
	s.mu.Unlock()
	if len(cmds) > 0 {
		_ = flushStdout(cmds[0].g)
	}
	for _, p := range cmds {
		_ = p.close()
		_ = p.cmd.Wait()
	}
	s.kids.Wait()
}

func (s *ioState) newFile(L *Thread, p *luaFile) Value {
	p.g = L.g
	if p.size == 0 {
		p.size = 4096
	}
	u := &userdata{hdr: hdr{KUserdata}, meta: s.meta, data: p}
	L.g.noteAlloc(userdataBytes + luaFileBytes)
	c := &L.g.ext().gc
	c.seq++
	p.seq = c.seq
	if p.std {
		s.std = append(s.std, u)
	} else {
		p.ud = weak.Make(u)
		s.mu.Lock()
		s.open[p] = true
		s.mu.Unlock()
		runtime.AddCleanup(u, s.collect, p)
		if s.exposed {
			L.g.gcTrack(mkUD(u), s.meta)
		}
	}
	return mkUD(u)
}

func (g *State) exposeOf(v Value) {
	if v.kind() == KUserdata {
		if _, ok := v.ud().data.(*luaFile); ok {
			g.expose()
		}
	}
}

// expose is called before the file metatable becomes visible to Lua. Normally
// Go GC finalizers close files, but once __gc can be replaced, open and future
// files switch to Lua-order __gc tracking.
func (g *State) expose() {
	s := ioGet(g.main)
	if s == nil || s.exposed {
		return
	}
	s.exposed = true
	s.mu.Lock()
	us := s.std
	for p := range s.open {
		if u := p.ud.Value(); u != nil {
			us = append(us, u)
		}
	}
	s.mu.Unlock()
	c := &g.ext().gc
	for _, u := range us {
		if u.meta != s.meta {
			continue
		}
		n := len(c.fin)
		if g.gcTrack(mkUD(u), s.meta); len(c.fin) > n {
			e, p := &c.fin[n], u.data.(*luaFile)
			e.seq = p.seq
			c.has[e.addr] = p.seq
		}
	}
	byOrder(c.fin)
}

func (s *ioState) forget(p *luaFile) {
	s.mu.Lock()
	delete(s.open, p)
	s.mu.Unlock()
}

func (s *ioState) collect(p *luaFile) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.open[p] {
		return
	}
	delete(s.open, p)
	_ = p.close()
	if p.cmd != nil {
		s.kids.Add(1)
		go func() { _ = p.cmd.Wait(); s.kids.Done() }()
	}
}

func toFile(L *Thread, i int) *luaFile {
	if v := L.arg(i); v.kind() == KUserdata {
		if p, ok := v.ud().data.(*luaFile); ok {
			return p
		}
	}
	L.typeError(i, "FILE*")
	return nil
}

func openFile(L *Thread) *luaFile {
	p := toFile(L, 1)
	if p.closed {
		L.errorf("attempt to use a closed file")
	}
	return p
}

func (s *ioState) closeFile(L *Thread, p *luaFile) int {
	if p.std {
		L.pushNil()
		L.pushStr("cannot close standard file")
		return 2
	}
	s.forget(p)
	err := p.close()
	if p.cmd != nil {
		return execResult(L, p.cmd.Wait())
	}
	return fileResult(L, err)
}

func (L *Thread) checkCStr(i int) string {
	s := L.checkStr(i)
	L.g.charge(len(s))
	return cStr(s)
}

func (L *Thread) optCStr(i int, d string) string {
	if L.arg(i).isNil() {
		return d
	}
	return L.checkCStr(i)
}

func checkMode(mode string) bool {
	if mode == "" || strings.IndexByte("rwa", mode[0]) < 0 {
		return false
	}
	m := strings.TrimPrefix(mode[1:], "+")
	return strings.Trim(m, "b") == ""
}

func openPath(name, mode string) (*os.File, error) {
	plus := strings.Contains(mode, "+")
	var flag int
	switch mode[0] {
	case 'r':
		flag = os.O_RDONLY
	case 'w':
		flag = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	case 'a':
		flag = os.O_WRONLY | os.O_CREATE | os.O_APPEND
	}
	if plus {
		flag = flag&^(os.O_WRONLY) | os.O_RDWR
	}
	f, err := os.OpenFile(name, flag, 0666)
	if err == nil && mode[0] == 'a' && !plus { // Lua "a" starts at EOF, "a+" at start
		_, _ = f.Seek(0, io.SeekEnd)
	}
	return f, err
}

func (s *ioState) retry(g *State, open func() (*os.File, error)) (*os.File, error) {
	f, err := open()
	if (errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE)) && s.reclaim(g) {
		f, err = open()
	}
	return f, err
}

func (s *ioState) reclaim(g *State) bool {
	const pause, wait = 100 * time.Millisecond, 10 * time.Millisecond
	if time.Since(s.futile) < pause {
		return false
	}
	count := func() int {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.open)
	}
	n := count()
	if s.exposed {
		g.collect(g.cur)
	}
	runtime.GC()
	for end := time.Now().Add(wait); time.Now().Before(end); time.Sleep(50 * time.Microsecond) {
		if count() < n {
			return true
		}
	}
	s.futile = time.Now()
	return false
}

func (s *ioState) mustOpen(L *Thread, name, mode string) Value {
	f, err := s.retry(L.g, func() (*os.File, error) { return openPath(name, mode) })
	if err != nil {
		L.errorf("%s", "cannot open file '"+name+"' ("+errnoText(err)+")")
	}
	return s.newFile(L, &luaFile{f: f, ro: mode == "r"})
}

func errnoText(err error) string {
	if pe, ok := err.(*os.PathError); ok {
		err = pe.Err
	}
	m := err.Error()
	if m != "" && m[0] >= 'a' && m[0] <= 'z' {
		m = string(m[0]-32) + m[1:]
	}
	return m
}

func readNumber(L *Thread, r *bufio.Reader) (Value, bool, error) {
	var b []byte
	c, err := r.ReadByte()
	for n := 0; err == nil && (c == ' ' || c-'\t' < 5); {
		n++
		if n >= workEvery {
			L.work(workEvery)
			n = 0
		}
		c, err = r.ReadByte()
	}
	ok := err == nil
	accept := func(set string) bool {
		if !ok || strings.IndexByte(set, c) < 0 {
			return false
		}
		if len(b) >= 200 {
			b = b[:0]
			ok = false
			return false
		}
		b = append(b, c)
		c, err = r.ReadByte()
		ok = err == nil
		return true
	}
	digits := "0123456789"
	accept("-+")
	count := 0
	if accept("0") {
		if accept("xX") {
			digits = "0123456789abcdefABCDEF"
		} else {
			count = 1
		}
	}
	for accept(digits) {
		count++
	}
	if accept(".") {
		for accept(digits) {
			count++
		}
	}
	exp := "eE"
	if len(digits) > 10 {
		exp = "pP"
	}
	if count > 0 && accept(exp) {
		accept("-+")
		for accept("0123456789") {
		}
	}
	if err == nil {
		_ = r.UnreadByte()
	}
	if err == io.EOF {
		err = nil
	}
	i, f, k := num.ParseNumber(string(b))
	switch k {
	case 1:
		return mkInt(i), true, err
	case 2:
		return mkFloat(f), true, err
	}
	return Nil, false, err
}

func readLineChunked(L *Thread, r *bufio.Reader) (string, error) {
	frag, err := r.ReadSlice('\n')
	if err == nil || !errors.Is(err, bufio.ErrBufferFull) {
		return string(frag), err
	}
	var sb strings.Builder
	var room growth
	for {
		room.want(L, sb.Len()+len(frag))
		sb.Write(frag)
		L.work(len(frag) >> 6)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return sb.String(), err
		}
		frag, err = r.ReadSlice('\n')
	}
}

func readAllChunked(L *Thread, r *bufio.Reader) (string, error) {
	var sb strings.Builder
	var room growth
	const chunk = 32 << 10
	for {
		room.want(L, sb.Len()+chunk)
		n, err := io.CopyN(&sb, r, chunk)
		if n > 0 {
			L.work(int(n) >> 6)
		}
		if err == io.EOF {
			return sb.String(), nil
		}
		if err != nil {
			return sb.String(), err
		}
	}
}

func gRead(L *Thread, p *luaFile, fmts []Value, argBase int) int {
	res, err := readValues(L, p, fmts, argBase)
	if err != nil {
		return fileResult(L, err)
	}
	for _, v := range res {
		L.push(v)
	}
	return len(res)
}

func readValues(L *Thread, p *luaFile, fmts []Value, argBase int) ([]Value, error) {
	if p.std && p.f == os.Stdin {
		_ = flushStdout(L.g)
	}
	r, err := p.reader()
	if err != nil {
		return nil, err
	}
	n := len(fmts)
	if n == 0 {
		fmts, n = []Value{mkStr("l")}, 1
	}
	res := make([]Value, 0, n)
	var rerr error
	for k := 0; k < n; k++ {
		var v Value
		ok := false
		f := fmts[k]
		if f.isNum() {
			c, isInt := toInteger(f)
			if !isInt {
				L.argError(argBase+k, "number has no integer representation")
			}
			if c < 0 || c >= 1<<47-64 { // Lua pre-allocates c bytes; larger sizes always fail
				L.errorf("resulting string too large")
			}
			if c == 0 {
				_, e := r.Peek(1)
				if ok = e == nil; ok {
					v = mkStr("")
				} else if e != io.EOF {
					rerr = e
				}
			} else {
				var sb strings.Builder
				var room growth
				const chunk = 32 << 10
				for rem := c; rem > 0; {
					step := min(rem, chunk)
					room.want(L, sb.Len()+int(step))
					n, e := io.CopyN(&sb, r, step)
					if n > 0 {
						L.work(int(n) >> 6)
					}
					rem -= n
					if e != nil {
						if e != io.EOF {
							rerr = e
						}
						break
					}
				}
				if ok = sb.Len() > 0; ok {
					v = mkStr(sb.String())
				}
			}
		} else {
			if !f.isStr() {
				L.argError(argBase+k, "string expected, got "+L.argTypeName(f))
			}
			s := strings.TrimPrefix(f.str(), "*")
			var c byte
			if s != "" {
				c = s[0]
			}
			switch c {
			case 'n':
				v, ok, rerr = readNumber(L, r)
			case 'l', 'L':
				line, e := readLineChunked(L, r)
				if e != nil && e != io.EOF {
					rerr = e
				}
				ok = line != ""
				if c == 'l' {
					line = strings.TrimSuffix(line, "\n")
				}
				if ok {
					v = mkStr(line)
				}
			case 'a':
				s, e := readAllChunked(L, r)
				rerr = e
				v, ok = mkStr(s), true
			default:
				L.argError(argBase+k, "invalid format")
			}
		}
		if rerr != nil {
			return nil, rerr
		}
		if !ok {
			res = append(res, Nil)
			break
		}
		L.g.chargeKey(&v)
		if v.isStr() {
			L.g.noteAlloc(int64(len(v.str())) + 32)
		}
		res = append(res, v)
	}
	return res, nil
}

func argsFrom(L *Thread, i int) []Value {
	var a []Value
	for n := L.nargs(); i <= n; i++ {
		a = append(a, L.arg(i))
	}
	return a
}

func gWrite(L *Thread, p *luaFile, first int, self Value) int {
	var err error
	for i, n := first, L.nargs(); i <= n; i++ {
		var s string
		if v := L.arg(i); v.isStr() {
			s = v.str()
		} else {
			s = L.checkStr(i)
		}
		L.g.charge(len(s))
		if e := p.write(s); e != nil {
			err = e
			break
		}
	}
	if err != nil {
		n := fileResult(L, err)
		L.pushInt(0)
		return n + 1
	}
	L.push(self)
	return 1
}

// Holds self so the file is not collected while iterating.
func linesIter(L *Thread, s *ioState, self Value, fmts []Value, toClose bool) Value {
	if len(fmts) > 250 {
		L.argError(252, "too many arguments")
	}
	return mkGoFn("for iterator", func(L *Thread) int {
		p := self.ud().data.(*luaFile)
		if p.closed {
			L.errorf("file is already closed")
		}
		res, err := readValues(L, p, fmts, 2)
		if err != nil {
			L.errorf("%s", errnoText(err))
		}
		for _, v := range res {
			L.push(v)
		}
		if len(res) > 0 && !res[0].isNil() {
			return len(res)
		}
		if toClose {
			s.forget(p)
			p.close()
		}
		return 0
	})
}

func openIO(L *Thread) {
	s := &ioState{open: map[*luaFile]bool{}}
	s.meta = L.newMeta("FILE*")
	L.g.registry.setStr(L, L.g.intern("_IOLIB"), mkUD(&userdata{hdr: hdr{KUserdata}, data: s}))
	stdin := s.newFile(L, &luaFile{f: os.Stdin, std: true, ro: true})
	stdout := s.newFile(L, &luaFile{std: true})
	stderr := s.newFile(L, &luaFile{f: os.Stderr, std: true, mode: bufNo})
	s.input, s.output = stdin, stdout

	methods := L.newLib([]libFn{
		{"close", func(L *Thread) int { return s.closeFile(L, openFile(L)) }},
		{"flush", func(L *Thread) int {
			p := openFile(L)
			return fileResult(L, p.flush())
		}},
		{"write", func(L *Thread) int { return gWrite(L, openFile(L), 2, L.arg(1)) }},
		{"read", func(L *Thread) int { p := openFile(L); return gRead(L, p, argsFrom(L, 2), 2) }},
		{"lines", func(L *Thread) int {
			openFile(L)
			L.push(linesIter(L, s, L.arg(1), argsFrom(L, 2), false))
			return 1
		}},
		{"seek", func(L *Thread) int {
			p := openFile(L)
			wh := L.optCStr(2, "cur")
			var whence int
			switch wh {
			case "set":
				whence = io.SeekStart
			case "cur":
				whence = io.SeekCurrent
			case "end":
				whence = io.SeekEnd
			default:
				L.argError(2, "invalid option '"+wh+"'")
			}
			off := L.optInt(3, 0)
			f := p.f
			if f == nil {
				if f = stdoutFile(L.g); f == nil {
					return fileResult(L, syscall.ESPIPE)
				}
			}
			if err := p.flush(); err != nil {
				return fileResult(L, err)
			}
			if p.r != nil && whence == io.SeekCurrent {
				off -= int64(p.r.Buffered())
			}
			pos, err := f.Seek(off, whence)
			if err != nil {
				return fileResult(L, err)
			}
			p.r = nil
			L.pushInt(pos)
			return 1
		}},
		{"setvbuf", func(L *Thread) int {
			p := openFile(L)
			m := L.checkCStr(2)
			var mode int
			switch m {
			case "no":
				mode = bufNo
			case "full":
				mode = bufFull
			case "line":
				mode = bufLine
			default:
				L.argError(2, "invalid option '"+m+"'")
			}
			size := L.optInt(3, 4096)
			if err := p.flush(); err != nil {
				return fileResult(L, err)
			}
			p.mode, p.size = mode, int(min(max(size, 4096), math.MaxInt32)) // glibc ignores smaller buffer sizes
			L.pushBool(true)
			return 1
		}},
	})
	gc := func(L *Thread) int {
		if p := toFile(L, 1); !p.closed && !p.std {
			s.closeFile(L, p)
		}
		return 0
	}
	for _, e := range [...]struct {
		k string
		v Value
	}{
		{"__name", mkStr("FILE*")},
		{"__index", mkTable(methods)},
		{"__gc", mkGoFn("__gc", gc)},
		{"__close", mkGoFn("__close", gc)},
		{"__tostring", mkGoFn("__tostring", func(L *Thread) int {
			if p := toFile(L, 1); p.closed {
				L.pushStr("file (closed)")
			} else {
				L.pushStr(fmt.Sprintf("file (%p)", p))
			}
			return 1
		})},
	} {
		s.meta.setStr(L, L.g.intern(e.k), e.v)
	}

	defFile := func(L *Thread, v Value, what string) *luaFile {
		p := v.ud().data.(*luaFile)
		if p.closed {
			L.errorf("default %s file is closed", what)
		}
		return p
	}
	selectFile := func(cur *Value, mode string) GoFn {
		return func(L *Thread) int {
			if a := L.arg(1); !a.isNil() {
				if a.isStr() || a.isNum() {
					*cur = s.mustOpen(L, L.checkCStr(1), mode)
				} else {
					openFile(L)
					*cur = a
				}
			}
			L.push(*cur)
			return 1
		}
	}
	lib := L.newLib([]libFn{
		{"input", selectFile(&s.input, "r")},
		{"output", selectFile(&s.output, "w")},
		{"open", func(L *Thread) int {
			name := L.checkCStr(1)
			mode := L.optCStr(2, "r")
			if !checkMode(mode) {
				L.argError(2, "invalid mode")
			}
			f, err := s.retry(L.g, func() (*os.File, error) { return openPath(name, mode) })
			if err != nil {
				return fileResult(L, err, name)
			}
			L.push(s.newFile(L, &luaFile{f: f, ro: mode[0] == 'r' && !strings.Contains(mode, "+")}))
			return 1
		}},
		{"popen", func(L *Thread) int {
			prog := L.checkCStr(1)
			mode := L.optCStr(2, "r")
			if mode != "r" && mode != "w" {
				L.argError(2, "invalid mode")
			}
			pr, pw, err := os.Pipe()
			if err != nil {
				return fileResult(L, err, prog)
			}
			L.flushFiles()
			cmd := sys.ShellCommand(prog)
			cmd.Stderr = os.Stderr
			mine, theirs := pr, pw
			if mode == "r" {
				cmd.Stdin, cmd.Stdout = os.Stdin, pw
			} else {
				mine, theirs = pw, pr
				cmd.Stdin, cmd.Stdout = pr, childStdout(L.g)
			}
			err = cmd.Start()
			theirs.Close()
			if err != nil {
				mine.Close()
				return fileResult(L, err, prog)
			}
			L.push(s.newFile(L, &luaFile{f: mine, cmd: cmd, ro: mode == "r"}))
			return 1
		}},
		{"tmpfile", func(L *Thread) int {
			f, err := s.retry(L.g, func() (*os.File, error) { return os.CreateTemp("", "lua_*") })
			if err != nil {
				return fileResult(L, err)
			}
			os.Remove(f.Name())
			L.push(s.newFile(L, &luaFile{f: f}))
			return 1
		}},
		{"close", func(L *Thread) int {
			if L.nargs() == 0 {
				if s.output.ud().data.(*luaFile).closed {
					L.errorf("attempt to use a closed file")
				}
				return s.closeFile(L, s.output.ud().data.(*luaFile))
			}
			return s.closeFile(L, openFile(L))
		}},
		{"type", func(L *Thread) int {
			v := L.checkAny(1)
			if v.kind() == KUserdata {
				if p, ok := v.ud().data.(*luaFile); ok {
					if p.closed {
						L.pushStr("closed file")
					} else {
						L.pushStr("file")
					}
					return 1
				}
			}
			L.pushNil()
			return 1
		}},
		{"write", func(L *Thread) int { return gWrite(L, defFile(L, s.output, "output"), 1, s.output) }},
		{"read", func(L *Thread) int {
			p := defFile(L, s.input, "input")
			return gRead(L, p, argsFrom(L, 1), 1)
		}},
		{"flush", func(L *Thread) int {
			return fileResult(L, defFile(L, s.output, "output").flush())
		}},
		{"lines", func(L *Thread) int {
			if L.arg(1).isNil() {
				if s.input.ud().data.(*luaFile).closed {
					L.errorf("attempt to use a closed file")
				}
				L.push(linesIter(L, s, s.input, argsFrom(L, 2), false))
				return 1
			}
			name := L.checkCStr(1)
			fmts := argsFrom(L, 2)
			v := s.mustOpen(L, name, "r")
			L.push(linesIter(L, s, v, fmts, true))
			L.pushNil()
			L.pushNil()
			L.push(v)
			return 4
		}},
	})
	for k, v := range map[string]Value{"stdin": stdin, "stdout": stdout, "stderr": stderr} {
		lib.setStr(L, L.g.intern(k), v)
	}
	L.setGlobal("io", mkTable(lib))
}
