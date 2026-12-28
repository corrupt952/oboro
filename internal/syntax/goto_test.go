package syntax

import (
	"strings"
	"testing"
)

func TestForwardGotoVisibility(t *testing.T) {
	const src = `goto L
do
	goto L
	::L:: x=1
end
function f()
	goto L
	::L:: x=2
end
do goto L end
goto M
::L:: x=3
::M:: x=4
goto L`
	tree, err := Parse("=goto", src)
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Free()
	want := map[int32]int32{1: 12, 3: 4, 7: 8, 10: 12, 11: 13, 14: 12}
	for _, node := range tree.Nodes {
		if node.Kind == KindGoto {
			if got := tree.Labels[node.A].Line; node.A == 0 || got != want[node.Line] {
				t.Fatalf("goto on line %d resolved to line %d, want %d", node.Line, got, want[node.Line])
			}
			delete(want, node.Line)
		}
	}
	if len(want) != 0 {
		t.Fatal("missing jumps", want)
	}
}

func TestForwardGotoErrorOrder(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"goto ok\ngoto one\ngoto two\n::ok::", "no visible label 'one' for <goto> at line 2"},
		{"goto ok\nbreak\ngoto bad\n::ok::", "break outside loop near 'break'"},
		{"goto L\nlocal x\ngoto L\nlocal y\n::L:: print(x)", "<goto L> at line 1 jumps into the scope of 'x'"},
		{"goto L\ndo goto L ::L:: end", "no visible label 'L' for <goto> at line 1"},
		{"goto L\nfunction f() goto L end\n::L::", "no visible label 'L' for <goto> at line 2"},
	} {
		if _, err := Parse("=goto", tc.src); err == nil || !strings.HasSuffix(err.Error(), tc.want) {
			t.Errorf("%q: got %v, want %s", tc.src, err, tc.want)
		}
	}
}

func TestGotoCloseFlag(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want uint32
	}{
		{"forward captured after goto", "do local x = 1; if c then goto L end; local f = function() return x end; ::L:: end", 1},
		{"backward captured after goto", "::L:: local x = 1; if c then goto L end; local f = function() return x end", 1},
		{"repeat until captures after backward goto", "::L:: repeat local x = 1; if c then goto L end until (function() return x end)()", 1},
		{"repeat until captures after forward goto", "do repeat local x = 1; if c then goto L end until (function() return x end)() ::L:: end", 1},
		{"repeat until label inside repeat", "repeat local x = 1; if c then goto L end; ::L:: until (function() return x end)()", 0},
		{"trailing label exits captured", "do local x = 1; local function f() return x end; goto L; ::L:: end", 1},
		{"trailing label exits close", "do local x <close> = nil; goto L; ::L:: end", 1},
		{"trailing label exits plain", "do local x = 1; goto L; ::L:: end", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := Parse("=goto", tc.src)
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Free()
			found := 0
			for _, node := range tree.Nodes {
				if node.Kind == KindGoto {
					found++
					if node.C != tc.want {
						t.Errorf("C = %d, want %d", node.C, tc.want)
					}
				}
			}
			if found != 1 {
				t.Fatalf("got %d goto nodes, want 1", found)
			}
		})
	}
}

func TestForwardGotoMultipleAndMultiBlock(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{"goto L\nlocal x\ngoto L\n::L:: x=1", "<goto L> at line 1 jumps into the scope of 'x'"},
		{"goto L\nlocal x\ngoto L\nlocal y\ngoto L\n::L:: return x, y", "<goto L> at line 1 jumps into the scope of 'x'"},
		{"goto L\ndo\ngoto L\nlocal x\n::L:: x=1\nend\n::L::", "<goto L> at line 3 jumps into the scope of 'x'"},
		{"do\ngoto L\n::L::\nend\ngoto L\nlocal x\n::L:: x=1", "<goto L> at line 5 jumps into the scope of 'x'"},
		{"do\nlocal a\ndo\nlocal b\ngoto L\nend\nend\nlocal x\nlocal y\n::L::\nreturn x, y", "<goto L> at line 5 jumps into the scope of 'x'"},
		{"local z\ndo\nlocal a\ndo\nlocal b\ngoto L\nend\nend\nlocal x\nlocal y\n::L::\nreturn x, y", "<goto L> at line 6 jumps into the scope of 'x'"},
		{"do\nlocal a\ndo\nlocal b\ngoto L\nend\nlocal c\n::L::\nreturn c\nend", "<goto L> at line 5 jumps into the scope of 'c'"},
	} {
		if _, err := Parse("=goto", tc.src); err == nil || !strings.HasSuffix(err.Error(), tc.want) {
			t.Errorf("%q: got %v, want %s", tc.src, err, tc.want)
		}
	}
	tree, err := Parse("=goto", "local a\ngoto L\ndo\nlocal b\ngoto L\nend\n::L:: return a")
	if err != nil {
		t.Fatal(err)
	}
	defer tree.Free()
	count := 0
	for _, node := range tree.Nodes {
		if node.Kind == KindGoto {
			count++
			if got := tree.Labels[node.A].Line; got != 7 {
				t.Errorf("goto line %d resolved to %d, want 7", node.Line, got)
			}
		}
	}
	if count != 2 {
		t.Fatalf("got %d gotos, want 2", count)
	}
}

func TestForwardGotoInterleavedAndNestedReverse(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want map[int32]int32
	}{
		{
			"interleaved ab",
			"goto a\ngoto b\n::a::\n::b::",
			map[int32]int32{1: 3, 2: 4},
		},
		{
			"interleaved middle hole",
			"goto a\ngoto b\ngoto c\n::b::\n::a::\n::c::",
			map[int32]int32{1: 5, 2: 4, 3: 6},
		},
		{
			"nested function and block reverse",
			"goto a\nlocal function f()\n  goto a\n  do\n    goto a\n    ::a::\n  end\n  ::a::\nend\ndo\n  goto a\n  ::a::\nend\n::a::",
			map[int32]int32{1: 14, 3: 8, 5: 6, 11: 12},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tree, err := Parse("=goto", tc.src)
			if err != nil {
				t.Fatal(err)
			}
			defer tree.Free()
			seen := 0
			for _, node := range tree.Nodes {
				if node.Kind == KindGoto {
					seen++
					wantLine, ok := tc.want[node.Line]
					if !ok || node.A == 0 || tree.Labels[node.A].Line != wantLine {
						t.Errorf("goto line %d resolved to %d, want %d", node.Line, tree.Labels[node.A].Line, wantLine)
					}
				}
			}
			if seen != len(tc.want) {
				t.Fatalf("got %d gotos, want %d", seen, len(tc.want))
			}
		})
	}
}

func TestGotoGlobalVsLocalAttr(t *testing.T) {
	for _, src := range []string{
		"goto L\nglobal x = 1\n::L::\nreturn x",
		"goto L\nglobal <const> x = 1\n::L::\nreturn x",
		"goto L\nglobal *\n::L::\nreturn x",
		"do\ngoto L\nlocal x <const> = 1\n::L::\nend",
		"do\ngoto L\nlocal x <close> = nil\n::L::\nend",
	} {
		tree, err := Parse("=goto", src)
		if err != nil {
			t.Errorf("%q: unexpected error %v", src, err)
			continue
		}
		for _, node := range tree.Nodes {
			if node.Kind == KindGoto && node.C != 0 {
				t.Errorf("%q: expected C=0, got %d", src, node.C)
			}
		}
		tree.Free()
	}
	for _, src := range []string{
		"goto L\nlocal x <const> = 1\n::L::\nreturn x",
		"goto L\nlocal x <close> = nil\n::L::\nreturn x",
	} {
		want := "<goto L> at line 1 jumps into the scope of 'x'"
		if _, err := Parse("=goto", src); err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("%q: got %v, want %s", src, err, want)
		}
	}
}

func TestGotoConsecutiveTrailingLabels(t *testing.T) {
	for _, src := range []string{
		"do goto a; local x; ::a:: ::b:: end",
		"do goto a; goto b; local x; ::a:: ::b:: end",
	} {
		tree, err := Parse("=goto", src)
		if err != nil {
			t.Errorf("%q: unexpected error %v", src, err)
			continue
		}
		tree.Free()
	}
	for _, tc := range []struct{ src, want string }{
		{"repeat goto a; local x; ::a:: ::b:: until true", "<goto a> at line 1 jumps into the scope of 'x'"},
		{"repeat goto b; local x; ::a:: ::b:: until true", "<goto b> at line 1 jumps into the scope of 'x'"},
	} {
		if _, err := Parse("=goto", tc.src); err == nil || !strings.HasSuffix(err.Error(), tc.want) {
			t.Errorf("%q: got %v, want %s", tc.src, err, tc.want)
		}
	}
}

func TestGotoParserPoolReuse(t *testing.T) {
	for range 8 {
		if _, err := Parse("=err", "goto L\nlocal x = 1"); err == nil {
			t.Fatal("expected unresolved goto error")
		}
		tree, err := Parse("=ok", "goto L\n::L::\nreturn 1")
		if err != nil {
			t.Fatal(err)
		}
		resolved := false
		for _, node := range tree.Nodes {
			if node.Kind == KindGoto {
				resolved = node.A != 0 && tree.Labels[node.A].Line == 2
			}
		}
		tree.Free()
		if !resolved {
			t.Fatal("goto L did not resolve cleanly after error")
		}
	}

	var b strings.Builder
	for i := range 190 {
		b.WriteString("local v")
		b.WriteString(strings.Repeat("a", 1))
		b.WriteByte(byte('0' + i/100))
		b.WriteByte(byte('0' + (i/10)%10))
		b.WriteByte(byte('0' + i%10))
		b.WriteString(" = 1\n")
	}
	b.WriteString("goto L\nr = ")
	b.WriteString(strings.Repeat("(", 20))
	b.WriteString("1")
	b.WriteString(strings.Repeat(" + 1)", 20))
	b.WriteString("\n::L::\nreturn va000\n")
	recountSrc := b.String()

	if _, err := parse("=recount", &Input{Src: recountSrc, Done: true}, false); err != errRecount {
		t.Fatalf("expected errRecount, got %v", err)
	}
	tree, err := Parse("=recount", recountSrc)
	if err != nil {
		t.Fatal(err)
	}
	resolved := false
	for _, node := range tree.Nodes {
		if node.Kind == KindGoto {
			resolved = node.A != 0 && tree.Labels[node.A].Line == 193
		}
	}
	tree.Free()
	if !resolved {
		t.Fatal("goto L did not resolve cleanly after recount")
	}
	tree2, err := Parse("=after", "goto L\n::L::\nreturn 1")
	if err != nil {
		t.Fatal(err)
	}
	tree2.Free()
}
