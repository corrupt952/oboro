package oboro

import (
	"encoding/binary"
	"hash/crc64"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/corrupt952/oboro/internal/txtar"
)

func TestDumpRoundTrip(t *testing.T) {
	g := New(WithBinaryChunks())
	defer g.Close()
	var files []string
	err := filepath.WalkDir("testdata/diff", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(path, ".txtar") {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no lua test cases found under testdata/diff")
	}
	r := rand.New(rand.NewSource(1))
	roundTrips, corruptChecks := 0, 0
	for _, f := range files {
		ar, err := txtar.ParseFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range ar.Files {
			name := ""
			switch {
			case strings.HasSuffix(entry.Name, ".lua"):
				name = entry.Name
			case strings.HasSuffix(entry.Name, ".lua.hex"):
				name = strings.TrimSuffix(entry.Name, ".hex")
			default:
				continue
			}
			if name == "uncaught_syntax.lua" {
				continue
			}
			b, ok, err := txtar.DecodeFile(ar, name)
			if err != nil || !ok {
				t.Fatalf("%s: missing %s: %v", f, name, err)
			}
			src := string(b)
			if src != "" && src[0] == '#' {
				src = "--" + src
			}
			c, err := g.loadChunk(src, "@"+name, Nil)
			if err != nil {
				t.Fatalf("%s/%s: unexpected compile error: %v", f, name, err)
			}
			for _, strip := range []bool{false, true} {
				d := dumpProto(c.p, strip)
				p, err := undump(g, string(d))
				if err != nil {
					t.Errorf("%s/%s (strip=%v): %v", f, name, strip, err)
					continue
				}
				if string(dumpProto(p, strip)) != string(d) {
					t.Errorf("%s/%s (strip=%v): changed after round-trip", f, name, strip)
				}
				roundTrips++
				for n := 0; n < 10; n++ {
					q := append([]byte(nil), d...)
					q[dumpPrefix+r.Intn(len(q)-dumpPrefix)] = byte(r.Intn(256))
					binary.LittleEndian.PutUint64(q[dumpPrefix-8:], crc64.Checksum(q[dumpPrefix:], dumpCRC()))
					undump(g, string(q))
					corruptChecks++
				}
			}
		}
	}
	if roundTrips < 300 || corruptChecks < 3000 {
		t.Fatalf("too few dump checks ran: roundTrips=%d corruptChecks=%d", roundTrips, corruptChecks)
	}
}

func TestDumpNeedsOption(t *testing.T) {
	res, err := New().DoString("return string.dump(function() return 42 end)")
	if err != nil {
		t.Fatal(err)
	}
	bin := res[0].str()
	dir := t.TempDir()
	plain, shebang := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	reqShebang := filepath.Join(dir, "m.lua")
	for f, s := range map[string]string{plain: bin, shebang: "#!lua\n" + bin, reqShebang: "#!lua\n" + bin} {
		if err := os.WriteFile(f, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	lua := func(g *State, src string, arg any) ([]Value, error) {
		return g.DoString("local f, e = "+src+"; if not f then error(e, 0) end; return f()", arg)
	}
	call := func(f Function, err error) ([]Value, error) {
		if err != nil {
			return nil, err
		}
		return f.Call()
	}
	for name, run := range map[string]func(g *State) ([]Value, error){
		"Load":             func(g *State) ([]Value, error) { return call(g.Load(bin, "=x")) },
		"LoadEnv":          func(g *State) ([]Value, error) { return call(g.LoadEnv(bin, "=x", newTable(0, 0))) },
		"LoadFile":         func(g *State) ([]Value, error) { return call(g.LoadFile(plain)) },
		"LoadFile shebang": func(g *State) ([]Value, error) { return call(g.LoadFile(shebang)) },
		"load":             func(g *State) ([]Value, error) { return lua(g, "load(...)", bin) },
		"load mode b":      func(g *State) ([]Value, error) { return lua(g, "load(..., 'x', 'b')", bin) },
		"loadfile":         func(g *State) ([]Value, error) { return lua(g, "loadfile(...)", plain) },
		"require shebang": func(g *State) ([]Value, error) {
			return g.DoString(`package.path = ... .. "/?.lua"; return (require("m"))`, dir)
		},
	} {
		if _, err := run(New()); err == nil || !strings.Contains(err.Error(), "binary chunk") {
			t.Errorf("%s: not rejected by default: %v", name, err)
		}
		if v, err := run(New(WithBinaryChunks())); err != nil || len(v) != 1 || v[0] != mkInt(42) {
			t.Errorf("%s: failed with WithBinaryChunks: %v %v", name, v, err)
		}
	}
	if _, err := New(WithBinaryChunks()).Load(bin[:len(bin)-1], "=x"); err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Errorf("truncated chunk: %v", err)
	}
}

func TestDumpOpcodes(t *testing.T) {
	g := New(WithBinaryChunks())
	for raw := 0; raw < 256; raw++ {
		op := opcode(raw)
		p := &proto{MaxStack: 8, K: []Value{mkInt(1), mkInt(2)}, Protos: []*proto{{}}, Upvals: make([]upvalDesc, 1)}
		in := mkABC(op, 0, 0, 0)
		switch baseOp[op] {
		case opGetGlobal, opSetGlobal, opSetGlobalK, opGetField, opSetField, opSetFieldK, opSelf, opCheckGlobal:
			p.K[0] = mkStr("x")
		case opKArith:
			in |= instr(mmAdd) << 48
		}
		p.Code = []instr{in, mkABC(opReturn0, 0, 0, 0)}
		if got, want := validCode(p), raw < int(fuseEnd); got != want {
			t.Errorf("opcode %d: validCode = %v", raw, got)
		}
		if raw >= int(opCount) && raw < int(fuseEnd) && (clearHint(in).raw() >= opCount || clearHint(in).raw() != in.op()) {
			t.Errorf("fused opcode %d did not clear to base op", raw)
		}
	}
	c, err := g.main.loadChunk("local n = ...; if n % 3 == 0 then return 1 end return 2", "=x", Nil)
	if err != nil {
		t.Fatal(err)
	}
	fused := func(p *proto) (n int) {
		for _, i := range p.Code {
			if i.raw() >= opCount {
				n++
			}
		}
		return
	}
	p, err := undump(g, string(dumpProto(c.p, false)))
	if err != nil || fused(c.p) == 0 || fused(p) != fused(c.p) {
		t.Errorf("fused opcode count mismatch: %v", err)
	}
}

func TestDumpAfterRun(t *testing.T) {
	g := New(WithBinaryChunks())
	c, err := g.main.loadChunk(`
		local t = {n = 0, f = function(self) self.n = self.n + 1; self.m = 1; self.m = nil end}
		for i = 1, 100 do
			local e = {}
			for j = 1, 9 do e[j] = j end
			x = i; x = 1; y = x; t:f()
			for k, v in pairs(t) do y = k end
			for k, v in ipairs(e) do y = k end
			if i % 3 == 0 then y = t.n end
		end`, "=x", mkTable(g.globals))
	if err != nil {
		t.Fatal(err)
	}
	before := string(dumpProto(c.p, false))
	if _, err := g.Call(mkLua(c)); err != nil {
		t.Fatal(err)
	}
	if string(dumpProto(c.p, false)) != before {
		t.Error("dump changed after execution (missing opcode in clearHint)")
	}
}
