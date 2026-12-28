package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("OBORO_TEST_MAIN") != "" {
		os.Exit(run(append([]string{"lua"}, os.Args[1:]...)))
	}
	os.Exit(m.Run())
}

func TestErrorReport(t *testing.T) {
	const obj = `local function O(f) return setmetatable({},{__tostring=f}) end `
	const inC = "\t[C]: in global 'error'\n"
	const main = "\tx.lua:1: in main chunk\n\t[C]: in ?\n"
	const tb = "stack traceback:\n" + inC + main
	const inner = "stack traceback:\n" + inC + "\tx.lua:1: in function <x.lua:1>\n\t[C]: in ?\n"
	for _, c := range []struct{ src, want string }{
		{`error('',0)`, "\n" + tb},
		{`error('stack',0)`, "stack\n" + tb},
		{`error('stack traceback:',0)`, "stack traceback:\n" + tb},
		{`error('\nabc',0)`, "\nabc\n" + tb},
		{`error('abc\n',0)`, "abc\n\n" + tb},
		{`error('\n',0)`, "\n\n" + tb},
		{`error('a\0b',0)`, "a\n" + tb},
		{`error(12)`, "12\n" + tb},
		{`error()`, "(error object is a nil value)\n" + tb},
		{`error(true)`, "(error object is a boolean value)\n" + tb},
		{`error({})`, "(error object is a table value)\n" + tb},
		{obj + `error(O(function() return "ts" end))`, "ts\n"},
		{obj + `error(O(function() return "" end))`, "\n"},
		{obj + `error(O(function() return "a\nb\n" end))`, "a\nb\n\n"},
		{obj + `error(O(function() return 1 end))`, "(error object is a table value)\n" + tb},
		{obj + `error(O(function() error("in",0) end))`, "in\n" + inner + inC + main},
		{obj + `error(O(function() error("",0) end))`, "\n" + inner + inC + main},
		{`local a<close> =setmetatable({},{__close=function() error("c",0) end}) error("m",0)`, "c\n" + inner},
		{obj + `local a<close> =setmetatable({},{__close=function() error(O(function() return "T" end)) end}) error("m",0)`, "T\n"},
		{obj + `local a<close> =setmetatable({},{__close=function() error("",0) end}) error(O(function() return "T" end))`, "\n" + inner},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "x.lua"), []byte(c.src), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Args[0], "x.lua")
		cmd.Dir, cmd.Env = dir, append(os.Environ(), "OBORO_TEST_MAIN=1")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 1 {
			t.Errorf("%s: %v", c.src, err)
		}
		if lua := os.Getenv("OBORO_REF"); lua != "" {
			ref := exec.Command(lua, "x.lua")
			ref.Args[0], ref.Dir = "lua", dir
			var b bytes.Buffer
			ref.Stderr = &b
			ref.Run()
			if b.String() != "lua: "+c.want {
				t.Errorf("%s\nref:\n%s\nwant:\n%s", c.src, b.String(), c.want)
			}
		}
		if stderr.String() != "lua: "+c.want {
			t.Errorf("%s\ngot:\n%s\nwant:\n%s", c.src, stderr.String(), c.want)
		}
	}
}

func runCLI(t *testing.T, dir string, extraEnv []string, stdin []byte, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	cmd.Dir = dir
	env := make([]string, 0, len(os.Environ())+len(extraEnv)+1)
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "LUA_INIT") && !strings.HasPrefix(e, "LUA_PATH") {
			env = append(env, e)
		}
	}
	env = append(env, "OBORO_TEST_MAIN=1")
	env = append(env, extraEnv...)
	cmd.Env = env
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatal(err)
		}
	}
	return out.String(), errBuf.String(), code
}

func TestCLIFlagsAndIO(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "m.lua"), []byte(`log = (log or "") .. "L"; return {v = 7}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "args.lua"), []byte(`print(arg[0], arg[1], arg[2])`), 0o600); err != nil {
		t.Fatal(err)
	}

	out, errOut, code := runCLI(t, dir, nil, nil, "-e", `log = (log or "") .. "1"`, "-l", "m", "-e", `print(log, m.v)`)
	if code != 0 || errOut != "" || out != "1L\t7\n" {
		t.Fatalf("-e/-l order: code=%d out=%q err=%q", code, out, errOut)
	}

	out, errOut, code = runCLI(t, dir, []string{"LUA_INIT_5_5=init_val = 99"}, nil, "-e", `print(init_val)`)
	if code != 0 || errOut != "" || out != "99\n" {
		t.Fatalf("LUA_INIT_5_5: code=%d out=%q err=%q", code, out, errOut)
	}

	out, errOut, code = runCLI(t, dir, []string{"LUA_INIT_5_5=init_val = 99"}, nil, "-E", "-e", `print(init_val)`)
	if code != 0 || errOut != "" || out != "nil\n" {
		t.Fatalf("-E ignores LUA_INIT_5_5: code=%d out=%q err=%q", code, out, errOut)
	}

	out, errOut, code = runCLI(t, dir, nil, nil, "--", "args.lua", "-x", "y")
	if code != 0 || errOut != "" || out != "args.lua\t-x\ty\n" {
		t.Fatalf("-- args: code=%d out=%q err=%q", code, out, errOut)
	}

	dumpOut, errOut, code := runCLI(t, dir, nil, nil, "-e", `io.write(string.dump(function() print("bin-ok") end))`)
	if code != 0 || errOut != "" || !strings.HasPrefix(dumpOut, "\x1bLua") {
		t.Fatalf("dump chunk: code=%d err=%q", code, errOut)
	}
	out, errOut, code = runCLI(t, dir, nil, []byte("#!lua\n"+dumpOut), "-")
	if code != 0 || errOut != "" || out != "bin-ok\n" {
		t.Fatalf("stdin shebang binary: code=%d out=%q err=%q", code, out, errOut)
	}

	replIn := "a = 1 +\n2\nprint(a)\nerror('boom')\nprint('recovered')\n"
	out, errOut, code = runCLI(t, dir, nil, []byte(replIn), "-i")
	if code != 0 || !strings.Contains(out, ">> ") || !strings.Contains(out, "3\n") || !strings.Contains(out, "recovered\n") || !strings.Contains(errOut, "boom") {
		t.Fatalf("REPL multiline/recovery: code=%d out=%q err=%q", code, out, errOut)
	}
}
