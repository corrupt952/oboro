package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/corrupt952/oboro/internal/txtar"
)

var (
	diffUpdate = flag.Bool("update", false, "rewrite testdata/diff expected sections using -ref")
	diffRef    = flag.String("ref", "", "reference lua binary for differential comparison or -update")
)

type diffResult struct {
	stdout []byte
	stderr []byte
	code   int
}

func diffCaseNames(ar *txtar.Archive) []string {
	var names []string
	for _, f := range ar.Files {
		switch {
		case strings.HasSuffix(f.Name, ".lua"):
			names = append(names, strings.TrimSuffix(f.Name, ".lua"))
		case strings.HasSuffix(f.Name, ".lua.hex"):
			names = append(names, strings.TrimSuffix(f.Name, ".lua.hex"))
		}
	}
	return names
}

func TestDiff(t *testing.T) {
	if testing.Short() && !*diffUpdate && *diffRef == "" {
		t.Skip("skipping 160 differential CLI cases in -short mode")
	}
	archives, err := filepath.Glob(filepath.Join("..", "..", "testdata", "diff", "*.txtar"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(archives)
	if len(archives) == 0 {
		t.Fatal("no diff archives found under testdata/diff")
	}

	if *diffUpdate {
		ref := *diffRef
		if ref == "" {
			t.Fatal("-update requires -ref /path/to/lua")
		}
		for _, path := range archives {
			updateDiffArchive(t, path, ref)
		}
		return
	}

	selfExe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	total := 0
	for _, path := range archives {
		ar, err := txtar.ParseFile(path)
		if err != nil {
			t.Fatal(err)
		}
		topic := strings.TrimSuffix(filepath.Base(path), ".txtar")
		names := diffCaseNames(ar)
		total += len(names)
		for _, caseName := range names {
			scriptName := caseName + ".lua"
			src, ok, err := txtar.DecodeFile(ar, scriptName)
			if err != nil || !ok {
				t.Fatalf("%s: missing %s: %v", path, scriptName, err)
			}
			var want diffResult
			if *diffRef == "" {
				want = loadExpected(t, ar, caseName)
			}
			t.Run(topic+"/"+caseName, func(t *testing.T) {
				t.Parallel()
				expected := want
				if *diffRef != "" {
					expected = runDiffBinary(t, *diffRef, false, scriptName, src)
				}
				got := runDiffBinary(t, selfExe, true, scriptName, src)
				if msg := firstDiff(expected, got); msg != "" {
					t.Fatal(msg)
				}
			})
		}
	}
	if total < 160 {
		t.Fatalf("expected at least 160 diff cases, found %d", total)
	}
}

func updateDiffArchive(t *testing.T, path, ref string) {
	t.Helper()
	ar, err := txtar.ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	next := &txtar.Archive{Comment: ar.Comment}
	for _, caseName := range diffCaseNames(ar) {
		scriptName := caseName + ".lua"
		src, ok, err := txtar.DecodeFile(ar, scriptName)
		if err != nil || !ok {
			t.Fatalf("missing %s in %s: %v", scriptName, path, err)
		}
		a := runDiffBinary(t, ref, false, scriptName, src)
		b := runDiffBinary(t, ref, false, scriptName, src)
		if msg := firstDiff(a, b); msg != "" {
			t.Fatalf("unstable reference output for %s/%s: %s", path, caseName, msg)
		}
		next.Files = append(next.Files, txtar.EncodeFile(scriptName, src))
		if len(a.stdout) > 0 {
			next.Files = append(next.Files, txtar.EncodeFile(caseName+".out", a.stdout))
		}
		if len(a.stderr) > 0 {
			next.Files = append(next.Files, txtar.EncodeFile(caseName+".err", a.stderr))
		}
		if a.code != 0 {
			next.Files = append(next.Files, txtar.File{Name: caseName + ".code", Data: []byte(fmt.Sprintf("%d\n", a.code))})
		}
	}
	if err := os.WriteFile(path, txtar.Format(next), 0o644); err != nil {
		t.Fatal(err)
	}
}

func loadExpected(t *testing.T, ar *txtar.Archive, caseName string) diffResult {
	t.Helper()
	outB, ok, err := txtar.DecodeFile(ar, caseName+".out."+runtime.GOARCH)
	if err != nil {
		t.Fatalf("%s: %v", caseName, err)
	}
	if !ok {
		outB, _, err = txtar.DecodeFile(ar, caseName+".out")
		if err != nil {
			t.Fatalf("%s: %v", caseName, err)
		}
	}
	errB, ok, err := txtar.DecodeFile(ar, caseName+".err."+runtime.GOARCH)
	if err != nil {
		t.Fatalf("%s: %v", caseName, err)
	}
	if !ok {
		errB, _, err = txtar.DecodeFile(ar, caseName+".err")
		if err != nil {
			t.Fatalf("%s: %v", caseName, err)
		}
	}
	codeB, ok, err := txtar.DecodeFile(ar, caseName+".code")
	if err != nil {
		t.Fatalf("%s: %v", caseName, err)
	}
	code := 0
	if ok {
		code, err = strconv.Atoi(strings.TrimSpace(string(codeB)))
		if err != nil {
			t.Fatalf("%s: invalid code %q: %v", caseName, codeB, err)
		}
	}
	return diffResult{stdout: outB, stderr: errB, code: code}
}

func runDiffBinary(t *testing.T, exe string, self bool, scriptName string, src []byte) diffResult {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, scriptName), src, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, exe, scriptName)
	cmd.Dir = dir
	cmd.Env = cleanLuaEnv(self)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("timed out running %s", scriptName)
	}
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			t.Fatalf("exec %s: %v", scriptName, err)
		}
		code = ee.ExitCode()
	}
	errBytes := stderr.Bytes()
	if !self {
		errBytes = normStderr(errBytes, exe)
	}
	return diffResult{stdout: stdout.Bytes(), stderr: errBytes, code: code}
}

func cleanLuaEnv(self bool) []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "LUA_") || strings.HasPrefix(kv, "OBORO_TEST_MAIN=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "LC_ALL=C", "TZ=UTC")
	if runtime.GOOS != "windows" {
		if st, err := os.Stat("/tmp"); err == nil && st.IsDir() {
			env = append(env, "TMPDIR=/tmp")
		}
	}
	if self {
		env = append(env, "OBORO_TEST_MAIN=1")
	}
	return env
}

func normStderr(b []byte, exe string) []byte {
	abs, _ := filepath.Abs(exe)
	names := []string{exe, abs, filepath.Base(exe)}
	sort.Slice(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })
	lines := bytes.Split(b, []byte{'\n'})
	for i, line := range lines {
		for _, n := range names {
			if n == "" {
				continue
			}
			prefix := []byte(n + ": ")
			if bytes.HasPrefix(line, prefix) {
				lines[i] = append([]byte("lua: "), line[len(prefix):]...)
				break
			}
		}
	}
	return bytes.Join(lines, []byte{'\n'})
}

func firstDiff(want, got diffResult) string {
	for _, pair := range []struct {
		name string
		a, b []byte
	}{
		{"stdout", want.stdout, got.stdout},
		{"stderr", want.stderr, got.stderr},
	} {
		if bytes.Equal(pair.a, pair.b) {
			continue
		}
		la, lb := bytes.Split(pair.a, []byte{'\n'}), bytes.Split(pair.b, []byte{'\n'})
		n := max(len(la), len(lb))
		for i := range n {
			var x, y []byte
			hasX, hasY := i < len(la), i < len(lb)
			if hasX {
				x = la[i]
			}
			if hasY {
				y = lb[i]
			}
			if hasX != hasY || !bytes.Equal(x, y) {
				fmtLine := func(v []byte, ok bool) string {
					if !ok {
						return "<end of output>"
					}
					s := strconv.Quote(string(v))
					if len(s) > 400 {
						return s[:400] + "..."
					}
					return s
				}
				return fmt.Sprintf("%s line %d\n    expected: %s\n    actual:   %s",
					pair.name, i+1, fmtLine(x, hasX), fmtLine(y, hasY))
			}
		}
	}
	if want.code != got.code {
		return fmt.Sprintf("exit code\n    expected: %d\n    actual:   %d", want.code, got.code)
	}
	return ""
}
