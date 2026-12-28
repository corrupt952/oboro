package num

import (
	"math/rand"
	"strconv"
	"strings"
	"testing"
)

func TestIsDecimalMatchesParseFloat(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	const cs = "0123456789..eE+-x "
	for i := 0; i < 400000; i++ {
		b := make([]byte, r.Intn(8))
		for j := range b {
			b[j] = cs[r.Intn(len(cs))]
		}
		s := string(b)
		_, err := strconv.ParseFloat(s, 64)
		want := err == nil || err.(*strconv.NumError).Err == strconv.ErrRange
		if s != "" && (s[0] == '+' || s[0] == '-') || strings.Contains(s, "x") {
			continue
		}
		if isDecimal(s) != want {
			t.Fatalf("%q: %v, ParseFloat %v", s, !want, want)
		}
	}
	for _, s := range []string{"abc", "inf", "nan", "infinity", "1_0", "1.2.3", "1e", ".", "e5", "+-1", "--1", "- 1", "0x", "12px"} {
		if _, _, k := ParseNumber(s); k != 0 {
			t.Errorf("%q accepted as number", s)
		}
		if n := testing.AllocsPerRun(100, func() { ParseNumber(s) }); n != 0 && s != "0x" {
			t.Errorf("%q allocated %v times", s, n)
		}
	}
}
