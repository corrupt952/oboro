package osdate

import (
	"math"
	"math/rand/v2"
	"testing"
	"time"
)

func mustLoad(tb testing.TB, zone string) *time.Location {
	tb.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		tb.Skip(err)
	}
	return loc
}

func TestAppendFormat(t *testing.T) {
	ny := mustLoad(t, "America/New_York")
	for _, c := range []struct {
		format string
		unix   int64
		loc    *time.Location
		want   string
		err    string
	}{
		{"%c %Z", 0, time.UTC, "Thu Jan  1 00:00:00 1970 GMT", ""},
		{"%Y-%m-%d %H:%M:%S %z %Z", 1e9, ny, "2001-09-08 21:46:40 -0400 EDT", ""},
		{"%G-W%V-%u %g %C %y %j", 1609459200, time.UTC, "2020-W53-5 20 20 21 001", ""},
		{"%Y %C %y", -62198755200, time.UTC, "-1 -1 99", ""},
		{"%Ey%Od%%", 0, time.UTC, "7001%", ""},
		{"%d %Ez rest", 0, time.UTC, "", "invalid conversion specifier '%Ez rest'"},
		{"%s", 0, time.UTC, "", "invalid conversion specifier '%s'"},
		{"abc%", 0, time.UTC, "", "invalid conversion specifier '%'"},
		{"%c", math.MaxInt64, time.UTC, "", errDate.Error()},
	} {
		b, err := AppendFormat([]byte("> "), c.format, c.unix, c.loc)
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		if string(b) != "> "+c.want || msg != c.err {
			t.Errorf("AppendFormat(%q, %d, %v) = %q, %q", c.format, c.unix, c.loc, b, msg)
		}
	}
}

func TestJoin(t *testing.T) {
	ny := mustLoad(t, "America/New_York")
	for _, c := range []struct {
		f    Fields
		dst  int
		unix int64
		err  string
	}{
		{Fields{Year: 2021, Month: 1, Day: 4, Hour: 2, Min: 20}, -1, 1609744800, ""},
		{Fields{Year: 2021, Month: 1, Day: 4, Hour: 2, Min: 20}, 1, 1609741200, ""},
		{Fields{Year: 2020, Month: 13, Day: 0, Hour: 26, Min: 21, Sec: -60}, 0, 1609485600, ""},
		{Fields{Year: 2021, Month: 3, Day: 14, Hour: 2, Min: 20}, -1, 1615706400, ""},
		{Fields{Year: 2021, Month: 3, Day: 14, Hour: 2, Min: 20}, 0, 1615706400, ""},
		{Fields{Year: 2021, Month: 3, Day: 14, Hour: 2, Min: 20}, 1, 1615702800, ""},
		{Fields{Year: 2021, Month: 11, Day: 7, Hour: 1, Min: 20}, -1, 1636262400, ""},
		{Fields{Year: 2021, Month: 11, Day: 7, Hour: 1, Min: 20}, 0, 1636266000, ""},
		{Fields{Year: 2021, Month: 11, Day: 7, Hour: 1, Min: 20}, 1, 1636262400, ""},
		{Fields{Year: 1969, Month: 12, Day: 31, Hour: 18, Min: 59, Sec: 59}, -1, 0, errTime.Error()},
		{Fields{Year: 1 << 40, Month: 1 << 40, Day: 1}, -1, 0, "field 'year' is out-of-bound"},
		{Fields{Year: 2000, Month: 1 << 40, Day: 1}, -1, 0, "field 'month' is out-of-bound"},
	} {
		unix, norm, err := Join(c.f, c.dst, ny)
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		if unix != c.unix || msg != c.err {
			t.Errorf("Join(%v, %d) = %d, %q; want %d, %q", c.f, c.dst, unix, msg, c.unix, c.err)
		}
		if f, _ := Split(unix, ny); err == nil && f != norm {
			t.Errorf("Join(%v, %d) normalised to %v; want %v", c.f, c.dst, norm, f)
		}
	}
}

func TestNoPanic(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	locs := []*time.Location{time.UTC, time.Local, time.FixedZone("", -1), time.FixedZone("X", 1<<30)}
	for _, zone := range zones {
		locs = append(locs, mustLoad(t, zone))
	}
	n := func() int64 { return int64(r.Uint64()) >> r.IntN(64) }
	for range 300000 {
		loc := locs[r.IntN(len(locs))]
		format := []byte(randomFormat(r))
		format[r.IntN(len(format))] = byte(r.Uint32())
		AppendFormat(nil, string(format), n(), loc)
		Split(n(), loc)
		Join(Fields{Year: n(), Month: n(), Day: n(), Hour: n(), Min: n(), Sec: n()}, r.IntN(3)-1, loc)
	}
}

func TestAllocations(t *testing.T) {
	buf := make([]byte, 0, 256)
	loc := mustLoad(t, "America/New_York")
	if n := testing.AllocsPerRun(100, func() {
		AppendFormat(buf, "%c %x %X %p %A %B %Y-%m-%d %H:%M:%S %z %Z %G %V %j", 1.7e9, loc)
	}); n != 0 {
		t.Errorf("AppendFormat allocates %v times", n)
	}
}

func BenchmarkAppendFormat(b *testing.B) {
	for _, c := range []struct{ name, zone, format string }{
		{"c/UTC", "UTC", "%c"},
		{"c/New_York", "America/New_York", "%c"},
		{"ISO/UTC", "UTC", "%Y-%m-%d %H:%M:%S"},
		{"ISO/New_York", "America/New_York", "%Y-%m-%d %H:%M:%S"},
		{"week/UTC", "UTC", "%G-W%V-%u %j %U %W"},
	} {
		loc := mustLoad(b, c.zone)
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			buf := make([]byte, 0, 128)
			for b.Loop() {
				AppendFormat(buf, c.format, 1.7e9, loc)
			}
		})
	}
}

func BenchmarkSplit(b *testing.B) {
	loc := mustLoad(b, "America/New_York")
	b.ReportAllocs()
	for b.Loop() {
		Split(1.7e9, loc)
	}
}

func BenchmarkJoin(b *testing.B) {
	loc := mustLoad(b, "America/New_York")
	for _, c := range []struct {
		name string
		f    Fields
		dst  int
	}{
		{"plain", Fields{Year: 2023, Month: 11, Day: 14, Hour: 12}, -1},
		{"normalise", Fields{Year: 2023, Month: 25, Day: -400, Hour: 12, Sec: 1e6}, -1},
		{"isdst", Fields{Year: 2023, Month: 11, Day: 14, Hour: 12}, 1},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				Join(c.f, c.dst, loc)
			}
		})
	}
}
