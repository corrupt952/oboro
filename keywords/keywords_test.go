package keywords

import (
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"testing"
)

func TestMatcherSnapshot(t *testing.T) {
	if _, err := Compile(make([][]string, MaxGroups+1)); err == nil {
		t.Fatal("accepted a group without a mask bit")
	}
	groups := make([][]string, MaxGroups)
	for i := range groups {
		groups[i] = []string{fmt.Sprintf("\x00word%d.", i)}
	}
	groups[1] = []string{"\x00w", "\x00word"}
	groups[2] = []string{"\x00w", ""}
	m, err := Compile(groups)
	if err != nil {
		t.Fatal(err)
	}
	groups[0][0] = "missing"
	groups[1] = nil
	want := uint64(7 | 1<<63)
	var wg sync.WaitGroup
	for _, n := range []int{0, 128, 255, 256, 1024, 4096, 8192} {
		wg.Go(func() {
			text := strings.Repeat("x", n) + "\x00\x00word0.\x00word63."
			if got := m.Match(text); got != want {
				t.Errorf("length %d: got %x, want %x", len(text), got, want)
			}
			if got := m.Match(strings.Repeat("y", n)); got != 4 {
				t.Errorf("length %d: got %x, want 4", n, got)
			}
		})
	}
	wg.Wait()
}

func TestKeywordHits(t *testing.T) {
	groups := make([][]string, MaxGroups)
	for i := range groups {
		groups[i] = []string{fmt.Sprintf("missing%d.", i)}
	}
	groups[0] = nil
	groups[1] = []string{""}
	groups[2] = []string{"Color"}
	groups[3] = []string{"NSColor", "UIColor"}
	groups[4] = []string{"color"}
	groups[5] = []string{"色\x00\xff"}
	groups[63] = []string{"Color", "Color"}
	files := []string{"", "UIColor", strings.Repeat("x", 1024) + "UIColor色\x00\xff"}
	want := []uint64{3, 15 | 1<<63, 47 | 1<<63}
	m, err := Compile(groups)
	if err != nil {
		t.Fatal(err)
	}
	for i, text := range files {
		got := m.Match(text)
		if got != want[i] {
			t.Errorf("file %d: got %x want %x", i, got, want[i])
		}
	}
	if m, err := Compile(groups[:2]); err != nil || m.automaton != nil {
		t.Fatal("built a DFA for a small dictionary")
	}
	groups[6] = []string{strings.Repeat("x", maxDFAStates)}
	m, err = Compile(groups)
	if err != nil || m.automaton() != nil {
		t.Fatal("exceeded DFA state limit")
	}
	if got := m.Match(groups[6][0]); got != 3|1<<6 {
		t.Fatalf("fallback missed a rule: %x", got)
	}
}

func TestEmptyAndNilMatcher(t *testing.T) {
	var nilMatcher *Matcher
	if got := nilMatcher.Match("abc"); got != 0 {
		t.Fatalf("nil matcher returned %x", got)
	}
	if got := nilMatcher.Match(""); got != 0 {
		t.Fatalf("nil matcher on empty returned %x", got)
	}
	for _, groups := range [][][]string{nil, {}} {
		m, err := Compile(groups)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.Match(""); got != 0 {
			t.Fatalf("empty compile on empty text: got %x", got)
		}
		if got := m.Match("abc"); got != 0 {
			t.Fatalf("empty compile on abc: got %x", got)
		}
	}
}

func TestEarlyExitAllMatch(t *testing.T) {
	for _, tc := range []struct {
		name   string
		count  int
		single bool
		want   uint64
	}{
		{"64-single", MaxGroups, true, ^uint64(0)},
		{"64-multi", MaxGroups, false, ^uint64(0)},
		{"16-single", minDFAWords, true, (1 << minDFAWords) - 1},
		{"16-multi", minDFAWords, false, (1 << minDFAWords) - 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			groups := make([][]string, tc.count)
			var text strings.Builder
			for i := range groups {
				var w string
				if tc.single {
					w = fmt.Sprintf("k%d.", i)
				} else {
					w = fmt.Sprintf("%c%d.", 'a'+byte(i%26), i)
				}
				groups[i] = []string{w}
				text.WriteString(w)
			}
			m, err := Compile(groups)
			if err != nil {
				t.Fatal(err)
			}
			d := m.automaton()
			if d == nil {
				t.Fatal("expected DFA")
			}
			if d.single != tc.single {
				t.Fatalf("single=%v want %v", d.single, tc.single)
			}
			if d.all != tc.want {
				t.Fatalf("all=%x want %x", d.all, tc.want)
			}
			text.WriteString(strings.Repeat("z", m.minBytes))
			s := text.String()
			if got := m.Match(s); got != tc.want {
				t.Fatalf("Match got %x want %x", got, tc.want)
			}
			if got := d.match(s); got != tc.want {
				t.Fatalf("dfa.match got %x want %x", got, tc.want)
			}
		})
	}
}

func TestSingleFirstByteFastSkip(t *testing.T) {
	groups := make([][]string, minDFAWords)
	for i := range groups {
		groups[i] = []string{fmt.Sprintf("k%d.", i)}
	}
	m, err := Compile(groups)
	if err != nil {
		t.Fatal(err)
	}
	d := m.automaton()
	if d == nil || !d.single || d.first != 'k' {
		t.Fatalf("unexpected single-prefix DFA state: %+v", d)
	}
	for _, tc := range []struct {
		name string
		text string
		want uint64
	}{
		{"absent", strings.Repeat("x", m.minBytes), 0},
		{"first-at-last-byte", strings.Repeat("x", m.minBytes) + "k", 0},
		{"mismatch-then-skip", strings.Repeat("x", m.minBytes/2) + "k!" + strings.Repeat("x", m.minBytes/2) + "k7." + strings.Repeat("x", 64), 1 << 7},
		{"match-at-end", strings.Repeat("x", m.minBytes) + "k15.", 1 << 15},
	} {
		if got := m.Match(tc.text); got != tc.want {
			t.Errorf("%s: got %x want %x", tc.name, got, tc.want)
		}
	}

	oneByte := make([][]string, minDFAWords)
	for i := range oneByte {
		oneByte[i] = []string{"z"}
	}
	m1, err := Compile(oneByte)
	if err != nil {
		t.Fatal(err)
	}
	if d1 := m1.automaton(); d1 == nil || !d1.single || d1.first != 'z' {
		t.Fatalf("unexpected 1-byte DFA: %+v", d1)
	}
	all16 := uint64((1 << minDFAWords) - 1)
	if got := m1.Match(strings.Repeat("x", m1.minBytes)); got != 0 {
		t.Fatalf("1-byte absent: got %x", got)
	}
	if got := m1.Match(strings.Repeat("x", m1.minBytes) + "z"); got != all16 {
		t.Fatalf("1-byte at last byte: got %x want %x", got, all16)
	}
	if got := m1.Match("z" + strings.Repeat("x", m1.minBytes)); got != all16 {
		t.Fatalf("1-byte at start: got %x want %x", got, all16)
	}

	for _, first := range []byte{0x00, 0xff} {
		prefix := string([]byte{first})
		bg := make([][]string, minDFAWords)
		for i := range bg {
			bg[i] = []string{prefix + fmt.Sprintf("w%d.", i)}
		}
		mb, err := Compile(bg)
		if err != nil {
			t.Fatal(err)
		}
		db := mb.automaton()
		if db == nil || !db.single || db.first != first {
			t.Fatalf("first=0x%02x: unexpected DFA %+v", first, db)
		}
		if got := mb.Match(strings.Repeat("x", mb.minBytes)); got != 0 {
			t.Errorf("first=0x%02x absent: got %x", first, got)
		}
		if got := mb.Match(strings.Repeat("x", mb.minBytes) + prefix); got != 0 {
			t.Errorf("first=0x%02x last byte: got %x", first, got)
		}
		s := strings.Repeat("x", mb.minBytes/2) + prefix + "!" + strings.Repeat("x", mb.minBytes/2) + prefix + "w11."
		if got := mb.Match(s); got != 1<<11 {
			t.Errorf("first=0x%02x mismatch-then-match: got %x want %x", first, got, uint64(1<<11))
		}
	}
}

func TestExactDFABoundaries(t *testing.T) {
	groups := make([][]string, minDFAWords)
	for i := range minDFAWords - 1 {
		groups[i] = []string{fmt.Sprintf("%02d", i) + strings.Repeat("a", 254)}
	}
	rem := maxDFAStates - 1 - (minDFAWords-1)*256
	groups[minDFAWords-1] = []string{"15" + strings.Repeat("b", rem-2)}
	m, err := Compile(groups)
	if err != nil {
		t.Fatal(err)
	}
	d := m.automaton()
	if d == nil || len(d.out) != maxDFAStates {
		t.Fatalf("expected %d-state DFA, got %v", maxDFAStates, d)
	}
	if got := m.Match(strings.Repeat("z", m.minBytes) + groups[0][0] + groups[minDFAWords-1][0]); got != 1|1<<(minDFAWords-1) {
		t.Fatalf("maxDFAStates-1 hit: got %x", got)
	}
	if got := m.Match(strings.Repeat("z", m.minBytes)); got != 0 {
		t.Fatalf("maxDFAStates-1 miss: got %x", got)
	}

	groups[minDFAWords-1] = []string{"15" + strings.Repeat("b", rem-1)}
	mOver, err := Compile(groups)
	if err != nil {
		t.Fatal(err)
	}
	if mOver.automaton() != nil {
		t.Fatal("expected nil DFA at maxDFAStates total word length")
	}
	if got := mOver.Match(strings.Repeat("z", mOver.minBytes) + groups[0][0] + groups[minDFAWords-1][0]); got != 1|1<<(minDFAWords-1) {
		t.Fatalf("maxDFAStates fallback hit: got %x", got)
	}
	if got := mOver.Match(strings.Repeat("z", mOver.minBytes)); got != 0 {
		t.Fatalf("maxDFAStates fallback miss: got %x", got)
	}

	small := make([][]string, minDFAWords-1)
	for i := range small {
		small[i] = []string{fmt.Sprintf("w%d.", i)}
	}
	mSmall, err := Compile(small)
	if err != nil {
		t.Fatal(err)
	}
	if mSmall.automaton != nil {
		t.Fatal("built DFA below minDFAWords")
	}
	if got := mSmall.Match(strings.Repeat("z", 2048) + "w14."); got != 1<<14 {
		t.Fatalf("minDFAWords-1 match: got %x", got)
	}

	exact := append(small, []string{"w15."})
	mExact, err := Compile(exact)
	if err != nil {
		t.Fatal(err)
	}
	if mExact.automaton == nil || mExact.automaton() == nil {
		t.Fatal("expected DFA at minDFAWords")
	}
	hitWord := "w3."
	if got := mExact.Match(strings.Repeat("z", mExact.minBytes-1)); got != 0 {
		t.Fatalf("minBytes-1 miss: got %x", got)
	}
	if got := mExact.Match(strings.Repeat("z", mExact.minBytes-1-len(hitWord)) + hitWord); got != 1<<3 {
		t.Fatalf("minBytes-1 hit: got %x", got)
	}
	if got := mExact.Match(strings.Repeat("z", mExact.minBytes)); got != 0 {
		t.Fatalf("minBytes miss: got %x", got)
	}
	if got := mExact.Match(strings.Repeat("z", mExact.minBytes-len(hitWord)) + hitWord); got != 1<<3 {
		t.Fatalf("minBytes hit: got %x", got)
	}
}

func TestAllByteValuesAlphabet(t *testing.T) {
	groups := make([][]string, MaxGroups)
	for i := range groups {
		b := byte(4 * i)
		groups[i] = []string{string([]byte{b, b + 1, b + 2, b + 3})}
	}
	m, err := Compile(groups)
	if err != nil {
		t.Fatal(err)
	}
	d := m.automaton()
	if d == nil || d.width != 257 {
		t.Fatalf("expected width 257 DFA, got %+v", d)
	}
	rev := make([]byte, 256)
	for i := range rev {
		rev[i] = byte(255 - i)
	}
	revText := strings.Repeat(string(rev), (m.minBytes+255)/256)
	if got := m.Match(revText); got != 0 {
		t.Fatalf("reversed alphabet matched %x", got)
	}
	if got := m.Match(strings.Repeat("\x00", m.minBytes)); got != 0 {
		t.Fatalf("zero bytes matched %x", got)
	}
	subset := strings.Repeat("\x00", m.minBytes) + groups[0][0] + groups[31][0] + groups[63][0]
	if want := uint64(1 | 1<<31 | 1<<63); m.Match(subset) != want {
		t.Fatalf("subset got %x want %x", m.Match(subset), want)
	}
	asc := make([]byte, 256)
	for i := range asc {
		asc[i] = byte(i)
	}
	if got := m.Match(string(asc) + strings.Repeat("\xff", m.minBytes)); got != ^uint64(0) {
		t.Fatalf("full alphabet got %x want all", got)
	}
}

func TestEmptySliceAndNormalizationOnDFAPath(t *testing.T) {
	groups := make([][]string, minDFAWords+2)
	groups[0] = []string{}
	groups[1] = []string{strings.Repeat("x", maxDFAStates), ""}
	for i := 2; i < len(groups); i++ {
		groups[i] = []string{fmt.Sprintf("kw%d.", i)}
	}
	m, err := Compile(groups)
	if err != nil {
		t.Fatal(err)
	}
	d := m.automaton()
	if d == nil {
		t.Fatal("expected DFA after normalizing empty-string group")
	}
	if d.out[0] != 3 {
		t.Fatalf("out[0]=%x want 3", d.out[0])
	}
	if got := m.Match(""); got != 3 {
		t.Fatalf("empty text: got %x want 3", got)
	}
	if got := m.Match(strings.Repeat("z", m.minBytes)); got != 3 {
		t.Fatalf("DFA miss: got %x want 3", got)
	}
	if got := m.Match(strings.Repeat("z", m.minBytes) + "kw17."); got != 3|1<<17 {
		t.Fatalf("DFA hit: got %x want %x", got, uint64(3|1<<17))
	}
}

func TestOverlappingAndDuplicateGroups(t *testing.T) {
	groups := make([][]string, minDFAWords)
	groups[0] = []string{"a"}
	groups[1] = []string{"ab"}
	groups[2] = []string{"bc"}
	groups[3] = []string{"abc"}
	groups[4] = []string{"b"}
	groups[5] = []string{"c"}
	groups[6] = []string{"abc"}
	groups[7] = []string{"ab"}
	for i := 8; i < minDFAWords; i++ {
		groups[i] = []string{fmt.Sprintf("d%d.", i)}
	}
	m, err := Compile(groups)
	if err != nil {
		t.Fatal(err)
	}
	d := m.automaton()
	if d == nil {
		t.Fatal("expected DFA")
	}
	for _, tc := range []struct {
		text string
		want uint64
	}{
		{"", 0},
		{"a", 1 << 0},
		{"b", 1 << 4},
		{"c", 1 << 5},
		{"ab", 1<<0 | 1<<1 | 1<<4 | 1<<7},
		{"bc", 1<<2 | 1<<4 | 1<<5},
		{"abc", 1<<0 | 1<<1 | 1<<2 | 1<<3 | 1<<4 | 1<<5 | 1<<6 | 1<<7},
		{"ac", 1<<0 | 1<<5},
		{"ba", 1<<0 | 1<<4},
		{"cb", 1<<4 | 1<<5},
	} {
		if got := m.Match(tc.text); got != tc.want {
			t.Errorf("plain %q: got %x want %x", tc.text, got, tc.want)
		}
		padded := strings.Repeat("z", m.minBytes) + tc.text
		if got := m.Match(padded); got != tc.want {
			t.Errorf("dfa %q: got %x want %x", tc.text, got, tc.want)
		}
		if got := d.match(tc.text); got != plain(groups, tc.text) {
			t.Errorf("direct %q: dfa=%x plain=%x", tc.text, got, plain(groups, tc.text))
		}
	}
}

func TestAll64GroupsEmpty(t *testing.T) {
	groups := make([][]string, MaxGroups)
	for i := range groups {
		switch i % 3 {
		case 0:
			groups[i] = nil
		case 1:
			groups[i] = []string{}
		case 2:
			groups[i] = []string{""}
		}
	}
	m, err := Compile(groups)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Match(""); got != ^uint64(0) {
		t.Fatalf("Compile empty text: got %x", got)
	}
	if got := m.Match(strings.Repeat("x", 4096)); got != ^uint64(0) {
		t.Fatalf("Compile long text: got %x", got)
	}

	empty := make([][]string, MaxGroups)
	d := build(empty)
	if d == nil || d.all != ^uint64(0) || d.out[0] != d.all {
		t.Fatalf("expected out[0]==all==^0, got %+v", d)
	}
	if got := d.match(""); got != ^uint64(0) {
		t.Fatalf("dfa empty text: got %x", got)
	}
	if got := d.match(strings.Repeat("x", 4096)); got != ^uint64(0) {
		t.Fatalf("dfa long text: got %x", got)
	}
}

func TestKeywordDFAAgreesWithContains(t *testing.T) {
	r := rand.New(rand.NewSource(952))
	word := func(n int) string {
		b := make([]byte, n)
		for i := range b {
			b[i] = "aba\x00\xff"[r.Intn(5)]
		}
		return string(b)
	}
	for trial := range 100 {
		groups := make([][]string, MaxGroups)
		prefix := ""
		if trial%2 == 1 {
			prefix = word(1)
		}
		for i := range groups {
			groups[i] = []string{prefix + word(1+r.Intn(10)), prefix + word(2+r.Intn(8))}
		}
		d := build(groups)
		if d == nil {
			t.Fatal("expected DFA")
		}
		for range 30 {
			s := word(r.Intn(512))
			if got, want := d.match(s), plain(groups, s); got != want {
				t.Fatalf("got %x want %x on %q", got, want, s)
			}
		}
	}
}

func BenchmarkKeywordBatch(b *testing.B) {
	groups := make([][]string, MaxGroups)
	for i := range groups {
		groups[i] = []string{fmt.Sprintf("feature%d.", i)}
	}
	m, err := Compile(groups)
	if err != nil {
		b.Fatal(err)
	}
	s := strings.Repeat("let field = feature1.value\n", 512)
	for _, mode := range []string{"contains", "dfa"} {
		b.Run(mode, func(b *testing.B) {
			b.SetBytes(int64(len(s)))
			for b.Loop() {
				var got uint64
				if mode == "dfa" {
					got = m.Match(s)
				} else {
					got = plain(groups, s)
				}
				if got != 2 {
					b.Fatalf("unexpected mask %x", got)
				}
			}
		})
	}
}

func TestWordsAtMaxDFAStatesLimit(t *testing.T) {
	many := make([][]string, 1)
	many[0] = make([]string, maxDFAStates)
	for i := range many[0] {
		many[0][i] = "a"
	}
	m, err := Compile(many)
	if err != nil || m.automaton != nil {
		t.Fatal("expected nil automaton when words == maxDFAStates")
	}
	if got := m.Match(strings.Repeat("b", 1024) + "a"); got != 1 {
		t.Fatalf("fallback at maxDFAStates words failed: got %x", got)
	}
}
