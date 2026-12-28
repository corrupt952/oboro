package osdate

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	dayNames   = "SunMonTueWedThuFriSat"
	monthNames = "JanFebMarAprMayJunJulAugSepOctNovDec"
)

var (
	longDays = [...]string{"Sunday", "Monday", "Tuesday", "Wednesday",
		"Thursday", "Friday", "Saturday"}
	longMonths = [...]string{"January", "February", "March", "April", "May", "June",
		"July", "August", "September", "October", "November", "December"}
)

const (
	modifiedE = "cCxXyY"
	modifiedO = "deHImMSuUVwWy"
)

func AppendFormat(dst []byte, format string, unix int64, loc *time.Location) ([]byte, error) {
	return AppendFormatCheck(dst, format, unix, loc, nil)
}

func AppendFormatCheck(dst []byte, format string, unix int64, loc *time.Location, check func(n int)) ([]byte, error) {
	f, zone, offset, ok := split(unix, loc)
	if !ok {
		return dst, errDate
	}
	b := dst
	nextCheck := len(dst) + 4096
	for i := 0; i < len(format); i++ {
		if check != nil && len(b) >= nextCheck {
			check(len(b))
			nextCheck = len(b) + 4096
		}
		if format[i] != '%' {
			b = append(b, format[i])
			continue
		}
		spec := i + 1
		if i++; i >= len(format) {
			return dst, badSpecifier(format[spec:])
		}
		c := format[i]
		if c == 'E' || c == 'O' {
			accepted := modifiedE
			if c == 'O' {
				accepted = modifiedO
			}
			if i++; i >= len(format) || strings.IndexByte(accepted, format[i]) < 0 {
				return dst, badSpecifier(format[spec:])
			}
			c = format[i]
		}
		if b, ok = appendConv(b, c, &f, zone, offset); !ok {
			return dst, badSpecifier(format[spec:])
		}
	}
	if check != nil && len(b) >= nextCheck {
		check(len(b))
	}
	return b, nil
}

func badSpecifier(rest string) error {
	rest, _, _ = strings.Cut(rest, "\x00")
	return fmt.Errorf("invalid conversion specifier '%%%s'", rest)
}

func appendConv(b []byte, c byte, f *Fields, zone string, offset int64) (_ []byte, ok bool) {
	switch c {
	case '%':
		b = append(b, '%')
	case 'n':
		b = append(b, '\n')
	case 't':
		b = append(b, '\t')
	case 'a':
		b = append(b, dayNames[3*(f.WDay-1):][:3]...)
	case 'A':
		b = append(b, longDays[f.WDay-1]...)
	case 'b', 'h':
		b = append(b, monthNames[3*(f.Month-1):][:3]...)
	case 'B':
		b = append(b, longMonths[f.Month-1]...)
	case 'c':
		b = append(b, dayNames[3*(f.WDay-1):][:3]...)
		b = append(b, ' ')
		b = append(b, monthNames[3*(f.Month-1):][:3]...)
		b = append(b, ' ')
		b = append2(b, f.Day, ' ')
		b = append(b, ' ')
		b = appendClock(b, f.Hour, f)
		b = append(b, ' ')
		b = appendYear(b, f.Year)
	case 'C':
		century, _ := floorDiv(int64(int32(f.Year)), 100)
		b = strconv.AppendInt(b, century, 10)
	case 'd':
		b = append2(b, f.Day, '0')
	case 'D', 'x':
		_, yy := floorDiv(f.Year, 100)
		b = append(append2(b, f.Month, '0'), '/')
		b = append(append2(b, f.Day, '0'), '/')
		b = append2(b, yy, '0')
	case 'e':
		b = append2(b, f.Day, ' ')
	case 'F':
		b = append(appendYear(b, f.Year), '-')
		b = append(append2(b, f.Month, '0'), '-')
		b = append2(b, f.Day, '0')
	case 'g':
		year, _ := isoWeek(f)
		_, yy := floorDiv(int64(int32(year)), 100)
		b = append2(b, yy, '0')
	case 'G':
		year, _ := isoWeek(f)
		b = appendYear(b, year)
	case 'H':
		b = append2(b, f.Hour, '0')
	case 'I':
		b = append2(b, hour12(f), '0')
	case 'j':
		b = append(b, byte('0'+f.YDay/100))
		b = append2(b, f.YDay%100, '0')
	case 'm':
		b = append2(b, f.Month, '0')
	case 'M':
		b = append2(b, f.Min, '0')
	case 'p':
		b = appendAMPM(b, f)
	case 'r':
		b = append(appendClock(b, hour12(f), f), ' ')
		b = appendAMPM(b, f)
	case 'R':
		b = append(append2(b, f.Hour, '0'), ':')
		b = append2(b, f.Min, '0')
	case 'S':
		b = append2(b, f.Sec, '0')
	case 'T', 'X':
		b = appendClock(b, f.Hour, f)
	case 'u':
		b = append(b, byte('1'+(f.WDay+5)%7))
	case 'U':
		b = append2(b, (f.YDay-f.WDay+7)/7, '0')
	case 'V':
		_, week := isoWeek(f)
		b = append2(b, week, '0')
	case 'w':
		b = append(b, byte('0'+f.WDay-1))
	case 'W':
		b = append2(b, (f.YDay-1-(f.WDay+5)%7+7)/7, '0')
	case 'y':
		_, yy := floorDiv(f.Year, 100)
		b = append2(b, yy, '0')
	case 'Y':
		b = appendYear(b, f.Year)
	case 'z':
		sign := byte('+')
		if offset < 0 {
			sign, offset = '-', -offset
		}
		b = append2(append(b, sign), offset/3600, '0')
		b = append2(b, offset/60%60, '0')
	case 'Z':
		b = append(b, zone...)
	default:
		return b, false
	}
	return b, true
}

func append2(b []byte, n int64, pad byte) []byte {
	if n >= 10 {
		pad = byte('0' + n/10)
	}
	return append(b, pad, byte('0'+n%10))
}

// Matches libc struct tm C int wraparound at the ends of the year range.
func appendYear(b []byte, year int64) []byte {
	return strconv.AppendInt(b, int64(int32(year)), 10)
}

func appendClock(b []byte, hour int64, f *Fields) []byte {
	b = append(append2(b, hour, '0'), ':')
	b = append(append2(b, f.Min, '0'), ':')
	return append2(b, f.Sec, '0')
}

func appendAMPM(b []byte, f *Fields) []byte {
	if f.Hour < 12 {
		return append(b, "AM"...)
	}
	return append(b, "PM"...)
}

func hour12(f *Fields) int64 { return (f.Hour+11)%12 + 1 }

func isoWeek(f *Fields) (year, week int64) {
	year = f.Year
	thursday := f.YDay - 1 - (f.WDay+5)%7 + 3
	if thursday < 0 {
		year--
		thursday += yearDays(year)
	} else if n := yearDays(year); thursday >= n {
		year++
		thursday -= n
	}
	return year, thursday/7 + 1
}

func yearDays(y int64) int64 {
	if isLeap(y) {
		return 366
	}
	return 365
}
