package osdate

import "time"

const (
	secsPerDay  = 24 * 60 * 60
	daysPerEra  = 400*365 + 97
	epochOffset = 719468
)

const maxUnix = 1 << 57

const (
	farFuture = 1 << 35
	// Year 5881581 (> 2^31 days after 1970); libc stops applying yearly DST rules here.
	rulesEnd     = 185542602134400
	lateDecember = 32535172800
)

func floorDiv(a, b int64) (q, r int64) {
	q, r = a/b, a%b
	if r < 0 {
		q, r = q-1, r+b
	}
	return q, r
}

func isLeap(y int64) bool { return y%4 == 0 && (y%100 != 0 || y%400 == 0) }

func daysFromCivil(y, m, d int64) int64 {
	m -= 3
	if m < 0 {
		m += 12
		y--
	}
	era, yoe := floorDiv(y, 400)
	return era*daysPerEra + yoe*365 + yoe/4 - yoe/100 + (153*m+2)/5 + d - 1 - epochOffset
}

func civil(local int64) (f Fields) {
	days, sec := floorDiv(local, secsPerDay)
	f.Hour, f.Min, f.Sec = sec/3600, sec/60%60, sec%60
	_, f.WDay = floorDiv(days+4, 7)
	f.WDay++

	era, doe := floorDiv(days+epochOffset, daysPerEra)
	yoe := (doe - doe/1460 + doe/36524 - doe/(daysPerEra-1)) / 365
	doy := doe - (365*yoe + yoe/4 - yoe/100)
	m := (5*doy + 2) / 153
	f.Day = doy - (153*m+2)/5 + 1
	f.Year = era*400 + yoe
	if m < 10 {
		f.Month = m + 3
		f.YDay = doy + 60
		if isLeap(f.Year) {
			f.YDay++
		}
	} else {
		f.Month = m - 9
		f.Year++
		f.YDay = doy - 305
	}
	return f
}

func zoneAt(unix int64, loc *time.Location) (name string, offset int64, isDST bool) {
	if loc == time.UTC {
		return "GMT", 0, false
	}
	// Go's time package misplaces yearly DST rules for very distant years; wrap by 400-year era.
	if unix >= rulesEnd {
		unix = lateDecember
	} else if unix > farFuture {
		unix = farFuture + (unix-farFuture)%(daysPerEra*secsPerDay)
	}
	t := time.Unix(unix, 0).In(loc)
	name, off := t.Zone()
	return name, int64(off), t.IsDST()
}

func split(unix int64, loc *time.Location) (f Fields, zone string, offset int64, ok bool) {
	if unix < -maxUnix || unix > maxUnix {
		return
	}
	zone, offset, dst := zoneAt(unix, loc)
	f = civil(unix + offset)
	f.IsDST = dst
	return f, zone, offset, f.Year >= minYear && f.Year <= maxYear
}
