package osdate

import (
	"fmt"
	"math"
	"time"
)

// Measured on reference libc mktime for searching a matching isdst offset.
const (
	searchStep  = 601200
	searchSteps = 381
)

func Join(f Fields, dst int, loc *time.Location) (unix int64, norm Fields, err error) {
	for _, c := range [...]struct {
		name       string
		value, off int64
	}{
		{"year", f.Year, 1900},
		{"month", f.Month, 1},
		{"day", f.Day, 0},
		{"hour", f.Hour, 0},
		{"min", f.Min, 0},
		{"sec", f.Sec, 0},
	} {
		if c.value < math.MinInt32+c.off || c.value > math.MaxInt32+c.off {
			return 0, Fields{}, fmt.Errorf("field '%s' is out-of-bound", c.name)
		}
	}
	years, month := floorDiv(f.Month-1, 12)
	want := daysFromCivil(f.Year+years, month+1, f.Day)*secsPerDay +
		f.Hour*3600 + f.Min*60
	// libc mktime ignores out-of-range seconds when choosing the zone, adding them afterward.
	sec := min(max(f.Sec, 0), 59)

	unix, ok := resolve(want+sec, dst, loc)
	if ok {
		unix += f.Sec - sec
		norm, _, _, ok = split(unix, loc)
	}
	// The C function reports errors with -1, so that time is lost too.
	if !ok || unix == -1 {
		return 0, Fields{}, errTime
	}
	return unix, norm, nil
}

func resolve(want int64, dst int, loc *time.Location) (unix int64, ok bool) {
	t, prev := want, int64(math.MinInt64)
	_, offset, isDST := zoneAt(t, loc)
	prevDST := false
	for range 8 {
		next := want - offset
		if next == t {
			if _, _, _, ok = split(t, loc); !ok {
				return 0, false
			}
			if dst < 0 || isDST == (dst > 0) {
				return t, true
			}
			return convert(want, t, dst > 0, loc), true
		}
		if next == prev {
			// DST gap: libc picks the side contradicting isdst (or the DST side when isdst < 0).
			if dst < 0 && (prevDST || !isDST) || dst >= 0 && prevDST != (dst > 0) {
				return prev, true
			}
		}
		prev, prevDST = t, isDST
		t = next
		_, offset, isDST = zoneAt(t, loc)
	}
	return 0, false
}

func convert(want, t int64, dst bool, loc *time.Location) int64 {
	for d := int64(searchStep); d <= searchSteps*searchStep; d += searchStep {
		for _, near := range [...]int64{t - d, t + d} {
			if _, offset, is := zoneAt(near, loc); is == dst {
				return want - offset
			}
		}
	}
	if dst {
		return t - 3600
	}
	return t + 3600
}
