package oboro

import (
	"context"
	"errors"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/corrupt952/oboro/internal/osdate"
	"github.com/corrupt952/oboro/internal/sys"
)

func ioErrText(err error) (string, int) {
	msg, code, ok := sys.Errno(err)
	if !ok {
		var pe *fs.PathError
		if msg = err.Error(); errors.As(err, &pe) {
			msg = pe.Err.Error()
		}
	}
	if msg != "" && msg[0] >= 'a' && msg[0] <= 'z' {
		msg = string(msg[0]-32) + msg[1:]
	}
	return msg, code
}

func fileResult(L *Thread, err error, name ...string) int {
	if err == nil {
		L.pushBool(true)
		return 1
	}
	msg, code := ioErrText(err)
	if len(name) > 0 { // keep ": " even when name is empty
		msg = name[0] + ": " + msg
	}
	L.pushNil()
	L.pushStr(msg)
	L.pushInt(int64(code))
	return 3
}

func execResult(L *Thread, err error) int {
	what, code := "exit", 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return fileResult(L, err)
		}
		code = ee.ExitCode()
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			what, code = "signal", int(ws.Signal())
		}
	}
	if what == "exit" && code == 0 {
		L.pushBool(true)
	} else {
		L.pushNil()
	}
	L.pushStr(what)
	L.pushInt(int64(code))
	return 3
}

func dateFields(L *Thread, tab Value, f *osdate.Fields) {
	set := func(k string, v Value) { L.setIndex(tab, mkStr(k), v) }
	set("year", mkInt(f.Year))
	set("month", mkInt(f.Month))
	set("day", mkInt(f.Day))
	set("hour", mkInt(f.Hour))
	set("min", mkInt(f.Min))
	set("sec", mkInt(f.Sec))
	set("yday", mkInt(f.YDay))
	set("wday", mkInt(f.WDay))
	set("isdst", mkBool(f.IsDST))
}

func dateField(L *Thread, tab Value, key string, def, delta int64) int64 {
	v := L.index(tab, mkStr(key))
	L.g.chargeKey(&v)
	i, ok := L.toInteger(v)
	if !ok {
		if !v.isNil() {
			L.errorf("field '%s' is not an integer", key)
		}
		if def < 0 {
			L.errorf("field '%s' missing in date table", key)
		}
		return def
	}
	if i >= 0 && i-delta > math.MaxInt32 || i < 0 && i < math.MinInt32+delta {
		L.errorf("field '%s' is out-of-bound", key)
	}
	return i
}

// gmt makes %Z format as "GMT" when the format starts with "!".
var gmt = time.FixedZone("GMT", 0)

func openOS(L *Thread) { L.setGlobal("os", mkTable(copyLib(shared().os))) }

func osLib(L *Thread) *Table {
	start := time.Now()
	return L.newLib([]libFn{
		{"clock", func(L *Thread) int {
			d, ok := sys.CPUTime()
			if !ok {
				d = time.Since(start)
			}
			L.pushFloat(float64(d) / 1e9)
			return 1
		}},
		{"date", func(L *Thread) int {
			f := L.optStr(1, "%c")
			unix := time.Now().Unix()
			if !L.arg(2).isNil() {
				unix = L.checkInt(2)
			}
			loc := time.Local
			if strings.HasPrefix(f, "!") {
				f, loc = f[1:], gmt
			}
			if strings.HasPrefix(f, "*t") {
				d, err := osdate.Split(unix, loc)
				if err != nil {
					L.errorf("%s", err.Error())
				}
				tab := mkTable(newTable(0, 9))
				L.g.noteAlloc(tableAllocBytes(0, 9))
				dateFields(L, tab, &d)
				L.push(tab)
				return 1
			}
			L.g.charge(16 * len(f))
			var room growth
			b, err := osdate.AppendFormatCheck(nil, f, unix, loc, func(n int) {
				L.work(0)
				room.want(L, n)
			})
			if err != nil {
				if m := err.Error(); strings.HasPrefix(m, "invalid conversion") {
					L.argError(1, m)
				}
				L.errorf("%s", err.Error())
			}
			L.pushStr(string(b))
			return 1
		}},
		{"time", func(L *Thread) int {
			if L.arg(1).isNil() {
				L.pushInt(time.Now().Unix())
				return 1
			}
			L.checkTable(1)
			tab := L.arg(1)
			f := osdate.Fields{
				Year:  dateField(L, tab, "year", -1, 1900),
				Month: dateField(L, tab, "month", -1, 1),
				Day:   dateField(L, tab, "day", -1, 0),
				Hour:  dateField(L, tab, "hour", 12, 0),
				Min:   dateField(L, tab, "min", 0, 0),
				Sec:   dateField(L, tab, "sec", 0, 0),
			}
			dst := -1
			if v := L.index(tab, mkStr("isdst")); !v.isNil() {
				dst = 1
				if v.falsy() {
					dst = 0
				}
			}
			unix, norm, err := osdate.Join(f, dst, time.Local)
			if err != nil {
				L.errorf("%s", err.Error())
			}
			dateFields(L, tab, &norm)
			L.pushInt(unix)
			return 1
		}},
		{"difftime", func(L *Thread) int {
			a := L.checkInt(1)
			L.pushFloat(float64(a - L.checkInt(2)))
			return 1
		}},
		{"getenv", func(L *Thread) int {
			if v, ok := os.LookupEnv(L.checkCStr(1)); ok {
				L.pushStr(v)
			} else {
				L.pushNil()
			}
			return 1
		}},
		{"remove", func(L *Thread) int {
			name := L.checkCStr(1)
			return fileResult(L, sys.RemoveFile(name), name)
		}},
		{"rename", func(L *Thread) int {
			a, b := L.checkCStr(1), L.checkCStr(2)
			return fileResult(L, sys.RenameFile(a, b))
		}},
		{"tmpname", func(L *Thread) int {
			f, err := os.CreateTemp("", "lua_*")
			if err != nil {
				L.errorf("unable to generate a unique filename")
			}
			f.Close()
			L.pushStr(f.Name())
			return 1
		}},
		{"setlocale", func(L *Thread) int {
			loc := L.optCStr(1, "")
			hasLoc := !L.arg(1).isNil()
			cat := L.optCStr(2, "all")
			switch cat {
			case "all", "collate", "ctype", "monetary", "numeric", "time":
			default:
				L.argError(2, "invalid option '"+cat+"'")
			}
			if !hasLoc || loc == "" || loc == "C" || loc == "POSIX" {
				L.pushStr("C")
			} else {
				L.pushNil()
			}
			return 1
		}},
		{"execute", func(L *Thread) int {
			if L.arg(1).isNil() {
				L.pushBool(sys.HasShell())
				return 1
			}
			ctx := L.Context()
			cmd := sys.ShellCommandContext(ctx, L.checkCStr(1))
			L.flushFiles()
			cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, childStdout(L.g), os.Stderr
			err := cmd.Run()
			_ = flushStdout(L.g)
			if ctx.Err() != nil {
				if context.Cause(ctx) == errInterrupted {
					x := L.g.ext()
					if m := x.intr.Load(); m != nil {
						x.taken(m)
						L.throw(mkStr(L.where(1) + *m))
					}
					L.throw(mkStr(L.where(1) + "interrupted!"))
				}
				L.throwLimit(L.g.errorValue(context.Cause(ctx)), nil)
			}
			return execResult(L, err)
		}},
		{"exit", func(L *Thread) int {
			code := 0
			switch v := L.arg(1); {
			case v.kind() == KFalse:
				code = 1
			case v.kind() == KTrue || v.isNil():
			default:
				code = int(L.checkInt(1))
			}
			if L.arg(2).kind() != KNil && !L.arg(2).falsy() {
				m := L.g.main
				L.g.cur, m.status = m, tsRunning
				_ = m.closeAll(0, nil, false)
				L.g.Close()
			}
			L.flushFiles()
			os.Exit(code)
			return 0
		}},
	})
}
