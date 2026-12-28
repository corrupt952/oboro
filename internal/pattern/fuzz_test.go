package pattern

import (
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func q(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		fmt.Fprintf(&b, "\\%03d", s[i])
	}
	b.WriteByte('"')
	return b.String()
}

func TestAgainstReference(t *testing.T) {
	ref := os.Getenv("LUA_REF")
	if ref == "" {
		t.Skip("LUA_REF not set")
	}
	atoms := []string{"a", "b", ".", "%a", "%A", "[ab]", "[^a]", "[a-c]", "(", ")", "()", "%1", "%2", "%b()", "%f[%a]", "%f[b]", "^", "$", "%(", "%)", "1", "%d", "[%d(]", "ab", "[^%w]", " ", "%s", "[", "%"}
	reps := []string{"", "", "", "*", "+", "-", "?"}
	r := rand.New(rand.NewSource(7))
	var in strings.Builder
	in.WriteString("local function f(s,p) local r=table.pack(pcall(string.find,s,p)) for i=1,r.n do io.write(tostring(r[i]),'|') end print() end\nlocal T={\n")
	var want []string
	for k := 0; k < 60000; k++ {
		var p, s string
		for n := r.Intn(7) + 1; n > 0; n-- {
			a := atoms[r.Intn(len(atoms))]
			if (a == "[" || a == "%") && r.Intn(5) > 0 {
				continue
			}
			p += a + reps[r.Intn(len(reps))]
		}
		if r.Intn(3) == 0 {
			p += "$"
		}
		if !IsSpecial(p) {
			p += ".?"
		}
		for n := r.Intn(12); n > 0; n-- {
			s += string("aabbc1( )"[r.Intn(9)])
		}
		fmt.Fprintf(&in, "{%s,%s},\n", q(s), q(p))
		m := &Matcher{Src: s, Prog: Compile(p, true)}
		a, b := m.Find(0)
		o := ""
		if m.Err == "" && a >= 0 {
			o = fmt.Sprintf("true|%d|%d|", a+1, b)
			for i := 0; i < m.Level; i++ {
				c := m.Cap[i]
				switch c.Len {
				case CapPosition:
					o += fmt.Sprint(c.Init+1, "|")
				case CapUnfinished:
					m.Err = "unfinished capture"
				default:
					o += s[c.Init:c.Init+c.Len] + "|"
				}
			}
		} else {
			o = "true|nil|"
		}
		if m.Err != "" {
			o = "false|" + m.Err + "|"
		}
		want = append(want, o+"  <- "+fmt.Sprintf("%q %q", s, p))
	}
	in.WriteString("}\nfor _,c in ipairs(T) do f(c[1],c[2]) end\n")
	name := t.TempDir() + "/f.lua"
	os.WriteFile(name, []byte(in.String()), 0o644)
	out, err := exec.Command(ref, name).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out[:min(len(out), 300)]))
	}
	bad := 0
	for i, l := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		if g, _, _ := strings.Cut(want[i], "  <- "); g != l {
			if bad++; bad < 15 {
				t.Errorf("ref %s got %s", l, want[i])
			}
		}
	}
	t.Log("bad", bad)
}
