// Command lua is the standalone oboro interpreter.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/corrupt952/oboro"
	"github.com/corrupt952/oboro/internal/errinfo"
	"github.com/corrupt952/oboro/internal/syntax"
)

const version = "Lua 5.5 (oboro, written in Go), independent of PUC-Rio"

func main() { os.Exit(run(os.Args)) }

type command struct {
	L    *oboro.State
	out  io.Writer
	name string
	sig  interrupts
}

type step struct {
	opt byte
	arg string
}

func (c *command) usage(bad string) int {
	switch bad {
	case "-e", "-l":
		fmt.Fprintf(os.Stderr, "%s: '%s' needs argument\n", c.name, bad)
	default:
		fmt.Fprintf(os.Stderr, "%s: unrecognized option '%s'\n", c.name, bad)
	}
	fmt.Fprintf(os.Stderr, "usage: %s [options] [script [args]]\nAvailable options are:\n"+
		"  -e stat   execute string 'stat'\n"+
		"  -i        enter interactive mode after executing 'script'\n"+
		"  -l mod    require library 'mod' into global 'mod'\n"+
		"  -l g=mod  require library 'mod' into global 'g'\n"+
		"  -v        show version information\n"+
		"  -E        ignore environment variables\n"+
		"  -W        turn warnings on\n"+
		"  --        stop handling options\n"+
		"  -         stop handling options and execute stdin\n", c.name)
	return 1
}

func run(argv []string) int {
	tuneGC()
	c := &command{out: os.Stdout, name: "lua"}
	if len(argv) > 0 && argv[0] != "" {
		c.name = argv[0]
	}
	var steps []step
	var showVersion, interactive, noEnv, hasExec bool
	i := 1
opts:
	for ; i < len(argv); i++ {
		a := argv[i]
		switch {
		case a == "-" || !strings.HasPrefix(a, "-"):
			break opts
		case a == "--":
			i++
			break opts
		case a == "-v":
			showVersion = true
		case a == "-i":
			interactive, showVersion = true, true
		case a == "-E":
			noEnv = true
		case a == "-W":
			steps = append(steps, step{'W', ""})
		case a[1] == 'e' || a[1] == 'l':
			s := a[2:]
			if s == "" {
				if i++; i >= len(argv) || strings.HasPrefix(argv[i], "-") && len(argv[i]) > 1 && a[1] == 'l' {
					return c.usage(a)
				}
				s = argv[i]
			}
			hasExec = hasExec || a[1] == 'e'
			steps = append(steps, step{a[1], s})
		default:
			return c.usage(a)
		}
	}
	if !isTerminal(os.Stdout) {
		c.out = &lazyWriter{w: bufio.NewWriterSize(os.Stdout, 64<<10)}
	}
	options := []oboro.Option{oboro.WithStdout(c.out), oboro.WithBinaryChunks()}
	if noEnv {
		options = append(options, oboro.WithoutEnv())
	}
	L := oboro.New(options...)
	c.L = L
	defer func() { _ = L.Flush() }()
	defer L.Close()

	if showVersion {
		_, _ = fmt.Fprintln(c.out, version)
	}
	script := i
	if script >= len(argv) {
		script = 0
	}
	arg := L.NewTable()
	for j, a := range argv {
		_ = arg.Set(j-script, a)
	}
	_ = L.Set("arg", arg)

	if !noEnv {
		if err := c.initEnv(); err != nil {
			return c.report(err)
		}
	}
	for _, s := range steps {
		var err error
		switch s.opt {
		case 'e':
			err = c.exec(s.arg, "=(command line)")
		case 'l':
			err = c.require(s.arg)
		case 'W':
			_, err = L.Call(L.Get("warn"), "@on")
		}
		if err != nil {
			return c.report(err)
		}
	}
	if script != 0 {
		if err := c.script(argv[script], script > 0 && argv[script-1] == "--"); err != nil {
			return c.report(err)
		}
	}
	switch {
	case interactive:
		c.repl()
	case script == 0 && !hasExec && !showVersion:
		if isTerminal(os.Stdin) {
			_, _ = fmt.Fprintln(c.out, version)
			c.repl()
		} else if err := c.stdin(nil); err != nil {
			return c.report(err)
		}
	}
	return 0
}

type lazyWriter struct {
	mu    sync.Mutex
	w     *bufio.Writer
	timer *time.Timer
	armed bool
}

const flushDelay = 20 * time.Millisecond

func (o *lazyWriter) arm() {
	if o.armed {
		return
	}
	o.armed = true
	if o.timer == nil {
		o.timer = time.AfterFunc(flushDelay, func() {
			o.mu.Lock()
			o.armed = false
			_ = o.w.Flush()
			o.mu.Unlock()
		})
	} else {
		o.timer.Reset(flushDelay)
	}
}

func (o *lazyWriter) Write(p []byte) (int, error) {
	o.mu.Lock()
	n, err := o.w.Write(p)
	o.arm()
	o.mu.Unlock()
	return n, err
}

func (o *lazyWriter) WriteString(s string) (int, error) {
	o.mu.Lock()
	n, err := o.w.WriteString(s)
	o.arm()
	o.mu.Unlock()
	return n, err
}

func (o *lazyWriter) Flush() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.w.Flush()
}

func (o *lazyWriter) File() *os.File { return os.Stdout }

func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0 && st.Name() != "null"
}

func (c *command) call(f oboro.Function, args ...any) ([]oboro.Value, error) {
	if runtime.GOOS != "js" && signal.Ignored(os.Interrupt) {
		return c.callIgnored(f, args)
	}
	c.sig.begin(c.L)
	defer c.sig.end()
	return f.Call(args...)
}

type interrupts struct {
	mu     sync.Mutex
	L      *oboro.State
	ch     chan os.Signal
	active bool
	timer  *time.Timer
}

// Skip registering the SIGINT handler for scripts shorter than signalDelay (~10% of startup cost).
const signalDelay = 5 * time.Millisecond

func (w *interrupts) begin(L *oboro.State) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.L, w.active = L, true
	if w.ch == nil && w.timer == nil {
		w.timer = time.AfterFunc(signalDelay, w.start)
	}
}

func (w *interrupts) start() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.active && w.ch == nil {
		w.timer = nil
		w.ch = make(chan os.Signal, 1)
		signal.Notify(w.ch, os.Interrupt)
		go w.wait(w.ch)
	}
}

func (w *interrupts) wait(ch chan os.Signal) {
	<-ch
	w.mu.Lock()
	defer w.mu.Unlock()
	signal.Stop(ch)
	w.ch = nil
	if w.active {
		w.L.Interrupt("interrupted!")
	} else {
		dieInterrupted()
	}
}

func (w *interrupts) end() {
	w.mu.Lock()
	w.active = false
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	w.L.Interrupt("")
	w.mu.Unlock()
}

func (c *command) callIgnored(f oboro.Function, args []any) ([]oboro.Value, error) {
	sig := make(chan os.Signal, 1)
	stop, done := make(chan struct{}), make(chan struct{})
	signal.Notify(sig, os.Interrupt)
	go func() {
		defer close(done)
		select {
		case <-sig:
			c.L.Interrupt("interrupted!")
			select {
			case <-sig:
				os.Exit(130)
			case <-stop:
			}
		case <-stop:
		}
	}()
	defer func() {
		signal.Stop(sig)
		close(stop)
		<-done
		c.L.Interrupt("")
	}()
	return f.Call(args...)
}

func (c *command) exec(src, name string) error {
	f, err := c.L.Load(src, name)
	if err == nil {
		_, err = c.call(f)
	}
	return err
}

func (c *command) initEnv() error {
	name := "LUA_INIT_5_5"
	v, ok := os.LookupEnv(name)
	if !ok {
		name = "LUA_INIT"
		if v, ok = os.LookupEnv(name); !ok {
			return nil
		}
	}
	if strings.HasPrefix(v, "@") {
		f, err := c.L.LoadFile(v[1:])
		if err == nil {
			_, err = c.call(f)
		}
		return err
	}
	return c.exec(v, "="+name)
}

func (c *command) require(s string) error {
	global, mod, ok := strings.Cut(s, "=")
	if !ok {
		global, mod = s, s
		if i := strings.IndexByte(global, '-'); i >= 0 {
			global = global[:i]
		}
	}
	r, err := c.L.Call(c.L.Get("require"), mod)
	if err != nil {
		return err
	}
	if len(r) == 0 {
		return nil
	}
	return c.L.Set(global, r[0])
}

func (c *command) script(path string, forced bool) error {
	t, ok := c.L.Get("arg").Table()
	if !ok {
		return errors.New("'arg' is not a table")
	}
	args := make([]any, 0, t.Len())
	for i := 1; i <= t.Len(); i++ {
		args = append(args, t.Get(i))
	}
	if path == "-" && !forced {
		return c.stdin(args)
	}
	f, err := c.L.LoadFile(path)
	if err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) {
			verb, why := "open", pe.Err.Error()
			if pe.Op != "open" {
				verb = "read"
			}
			err = fmt.Errorf("cannot %s %s: %s", verb, path, strings.ToUpper(why[:1])+why[1:])
		}
		return err
	}
	_, err = c.call(f, args...)
	return err
}

func (c *command) stdin(args []any) error {
	src, err := io.ReadAll(os.Stdin)
	if err != nil {
		return err
	}
	s := syntax.StripShebang(string(src))
	if strings.HasPrefix(s, "\n\x1b") {
		s = s[1:]
	}
	f, err := c.L.Load(s, "=stdin")
	if err == nil {
		_, err = c.call(f, args...)
	}
	return err
}

func (c *command) message(err error) string {
	msg, _, _ := strings.Cut(err.Error(), "\x00")
	var le *oboro.Error
	if errors.As(err, &le) && le.Traceback != "" && !errinfo.Described(le) {
		return msg + "\n" + le.Traceback
	}
	return msg
}

func (c *command) report(err error) int {
	_ = c.L.Flush()
	fmt.Fprintf(os.Stderr, "%s: %s\n", c.name, c.message(err))
	return 1
}

func (c *command) prompt(name, dflt string) {
	s := dflt
	if v := c.L.Get(name); !v.IsNil() {
		if r, err := c.L.Call(c.L.Get("tostring"), v); err == nil && len(r) > 0 {
			s = r[0].String()
		}
	}
	_, _ = io.WriteString(c.out, s)
	_ = c.L.Flush()
}

func (c *command) repl() {
	in := bufio.NewReader(os.Stdin)
	line := func() (string, bool) {
		s, err := in.ReadString('\n')
		return strings.TrimSuffix(s, "\n"), err == nil || s != ""
	}
	for {
		c.prompt("_PROMPT", "> ")
		src, ok := line()
		if !ok {
			break
		}
		if strings.HasPrefix(src, "=") {
			src = "return " + src[1:]
		}
		f, err := c.L.Load("return "+src, "=stdin")
		for err != nil {
			if f, err = c.L.Load(src, "=stdin"); err == nil || !strings.HasSuffix(err.Error(), "<eof>") {
				break
			}
			c.prompt("_PROMPT2", ">> ")
			more, ok := line()
			if !ok {
				break
			}
			src += "\n" + more
		}
		var r []oboro.Value
		if err == nil {
			r, err = c.call(f)
		}
		if err == nil && len(r) > 0 {
			args := make([]any, len(r))
			for i, v := range r {
				args[i] = v
			}
			if _, e := c.L.Call(c.L.Get("print"), args...); e != nil {
				err = fmt.Errorf("error calling 'print' (%s)", e)
			}
		}
		if err != nil {
			_ = c.L.Flush()
			fmt.Fprintln(os.Stderr, c.message(err))
		}
	}
	fmt.Fprintln(c.out)
}
