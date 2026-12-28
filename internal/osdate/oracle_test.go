package osdate

import (
	"bytes"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

const oracleScript = `
local function hex(s) return (s:gsub(".", function(c) return ("%02x"):format(c:byte()) end)) end
local function unhex(s) return (s:gsub("%x%x", function(h) return string.char(tonumber(h, 16)) end)) end
local names = {"year", "month", "day", "hour", "min", "sec", "wday", "yday", "isdst"}
local function fields(t)
  local r = {}
  for i, k in ipairs(names) do r[i] = tostring(t[k]) end
  return table.concat(r, " ")
end
local function join(w)
  local t = {}
  for i = 1, 6 do t[names[i]] = math.tointeger(w[i + 1]) end
  if w[8] ~= "-1" then t.isdst = w[8] == "1" end
  local ok, r = pcall(os.time, t)
  return ok and r .. " " .. fields(t) or "error " .. r
end
for line in io.lines() do
  local w = {}
  for s in line:gmatch("%S+") do w[#w + 1] = s end
  if w[1] == "D" then
    local ok, r = pcall(os.date, unhex(w[3] or ""), math.tointeger(w[2]))
    if not ok then r = r:match("^bad argument #1 to '[^']*' %((.*)%)$") or r end
    print((ok and "ok " or "error ") .. hex(r))
  elseif w[1] == "S" then
    local ok, r = pcall(os.date, "*t", math.tointeger(w[2]))
    print(ok and fields(r) or "error " .. r)
  elseif os.getenv("FRESH") then
    print(join(w))
  else
    os.time{year = 2021, month = 1, day = 1}
    local a = join(w)
    os.time{year = 2021, month = 7, day = 1}
    print(a .. "|" .. join(w))
  end
end`

func runOracle(t *testing.T, zone string, cases []string, env ...string) []string {
	t.Helper()
	lua, err := exec.LookPath("lua5.5")
	if err != nil {
		t.Skip("lua5.5 is not installed")
	}
	cmd := exec.Command(lua, "-e", oracleScript)
	cmd.Env = append(append(os.Environ(), "TZ="+zone, "LC_ALL=C"), env...)
	cmd.Stdin = strings.NewReader(strings.Join(cases, "\n") + "\n")
	cmd.Stderr = new(bytes.Buffer)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("lua5.5: %v\n%s", err, cmd.Stderr)
	}
	answers := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(answers) != len(cases) {
		t.Fatalf("lua5.5 gave %d answers to %d cases", len(answers), len(cases))
	}
	return answers
}

func fieldString(f Fields) string {
	return fmt.Sprint(f.Year, f.Month, f.Day, f.Hour, f.Min, f.Sec, f.WDay, f.YDay, f.IsDST)
}

func answer(c string, loc *time.Location) string {
	w := strings.Fields(c)
	n := make([]int64, len(w))
	for i, s := range w {
		n[i], _ = strconv.ParseInt(s, 10, 64)
	}
	switch w[0] {
	case "D":
		var format []byte
		if len(w) > 2 {
			fmt.Sscanf(w[2], "%x", &format)
		}
		if len(format) > 0 && format[0] == '!' {
			format, loc = format[1:], time.UTC
		}
		b, err := AppendFormat(nil, string(format), n[1], loc)
		if err != nil {
			return fmt.Sprintf("error %x", err.Error())
		}
		return fmt.Sprintf("ok %x", b)
	case "S":
		f, err := Split(n[1], loc)
		if err != nil {
			return "error " + err.Error()
		}
		return fieldString(f)
	}
	f := Fields{Year: n[1], Month: n[2], Day: n[3], Hour: n[4], Min: n[5], Sec: n[6]}
	unix, norm, err := Join(f, int(n[7]), loc)
	if err != nil {
		return "error " + err.Error()
	}
	return fmt.Sprint(unix) + " " + fieldString(norm)
}

func compare(t *testing.T, zone string, cases []string) {
	t.Helper()
	loc, err := loadZone(zone)
	if err != nil {
		t.Skip(err)
	}
	fresh, bad := 0, 0
	for i, want := range runOracle(t, zone, cases) {
		got := answer(cases[i], loc)
		if a, b, two := strings.Cut(want, "|"); two {
			if want = a; a != b || a != got {
				fresh++
				want = runOracle(t, zone, cases[i:i+1], "FRESH=1")[0]
			}
		}
		if got != want {
			if bad++; bad <= 10 {
				t.Errorf("%s: %s\n got %s\nwant %s", zone, cases[i], got, want)
			}
		}
	}
	t.Logf("%s: %d cases, %d asked to a new process, %d mismatches", zone, len(cases), fresh, bad)
}

var zones = []string{
	"UTC", "America/New_York", "Asia/Tokyo", "Europe/London", "Australia/Lord_Howe",
	"Pacific/Apia", "Europe/Dublin", "Africa/Casablanca", "America/Sao_Paulo",
}

func loadZone(zone string) (*time.Location, error) {
	if zone == "UTC" {
		return time.FixedZone("UTC", 0), nil
	}
	return time.LoadLocation(zone)
}

func transitions(loc *time.Location) (ts []int64) {
	for t := time.Unix(-2840140800, 0).In(loc); ; {
		_, end := t.ZoneBounds()
		if end.IsZero() || end.Year() > 2060 {
			return ts
		}
		ts = append(ts, end.Unix())
		t = end
	}
}

func randomTime(r *rand.Rand, ts []int64) int64 {
	switch k := r.IntN(8); {
	case k < 2:
		return 1.7e9 + r.Int64N(4e8) - 2e8
	case k < 4:
		return int64(int32(r.Uint32()))
	case k == 4:
		return r.Int64N(2e12) - 1e12
	case k == 5:
		return r.Int64N(13.6e16) - 6.8e16
	case k == 6 && len(ts) > 0:
		return ts[r.IntN(len(ts))] + r.Int64N(9) - 4
	}
	return int64(r.Uint64()) >> r.IntN(64)
}

func randomFormat(r *rand.Rand) string {
	const valid = "aAbBcCdDeFgGhHIjmMnprRStTuUVwWxXyYzZ%"
	var b []byte
	for range 1 + r.IntN(8) {
		switch k := r.IntN(60); {
		case k < 40:
			b = append(b, '%', valid[r.IntN(len(valid))])
		case k < 46:
			b = append(b, '%', 'E', modifiedE[r.IntN(len(modifiedE))])
		case k < 52:
			b = append(b, '%', 'O', modifiedO[r.IntN(len(modifiedO))])
		case k == 52:
			b = append(b, '%', byte(r.Uint32()))
		case k == 53:
			b = append(b, '%', "EO"[r.IntN(2)], byte(r.Uint32()))
		case k == 54:
			b = append(b, '%')
		default:
			b = append(b, byte(r.Uint32()))
		}
	}
	if b[0] == '*' || b[0] == '!' {
		b[0] = ' '
	}
	if r.IntN(8) == 0 {
		b = append([]byte{'!', ' '}, b...)
	}
	return string(b)
}

func randomJoin(r *rand.Rand, loc *time.Location, ts []int64) string {
	f, _ := Split(randomTime(r, ts)%6.8e16, loc)
	v := [...]int64{f.Year, f.Month, f.Day, f.Hour, f.Min, f.Sec}
	limits := [...]int64{math.MinInt32, math.MaxInt32, math.MinInt64, math.MaxInt64, minYear, maxYear}
	for i := range v {
		switch r.IntN(24) {
		case 0, 1, 2:
			v[i] += r.Int64N(201) - 100
		case 3:
			v[i] = int64(int32(r.Uint32()))
		case 4:
			if r.IntN(3) == 0 {
				v[i] = limits[r.IntN(len(limits))] + r.Int64N(5) - 2
			}
		}
	}
	if len(ts) > 0 && r.IntN(3) == 0 {
		f, _ := Split(ts[r.IntN(len(ts))]-7200, loc)
		v = [...]int64{f.Year, f.Month, f.Day, f.Hour, f.Min + r.Int64N(300), f.Sec}
	}
	return fmt.Sprint("J ", v[0], v[1], v[2], v[3], v[4], v[5], r.IntN(3)-1)
}

func TestRandomAgainstReference(t *testing.T) {
	dates, splits, joins := 30000, 6000, 18000
	if testing.Short() {
		dates, splits, joins = 1000, 300, 600
	}
	for i, zone := range zones {
		t.Run(zone, func(t *testing.T) {
			t.Parallel()
			loc, err := loadZone(zone)
			if err != nil {
				t.Skip(err)
			}
			r := rand.New(rand.NewPCG(uint64(i), 54))
			ts := transitions(loc)
			var cases []string
			for range dates {
				cases = append(cases, fmt.Sprintf("D %d %x", randomTime(r, ts), randomFormat(r)))
			}
			for range splits {
				cases = append(cases, fmt.Sprintf("S %d", randomTime(r, ts)))
			}
			for range joins {
				cases = append(cases, randomJoin(r, loc, ts))
			}
			compare(t, zone, cases)
		})
	}
}

func TestEdgesAgainstReference(t *testing.T) {
	const all = "%a %A %b %B %c %C %d %D %e %F %g %G %h %H %I %j %m %M %n %p %r %R %S %t %T %u %U %V %w %W %x %X %y %Y %z %Z %%"
	zones := zones
	if testing.Short() {
		zones = zones[:2]
	}
	for _, zone := range zones {
		var cases []string
		format := func(unix int64, s string) {
			cases = append(cases, fmt.Sprintf("D %d %x", unix, s))
		}
		for b := range 256 {
			for _, prefix := range []string{"%", "%E", "%O"} {
				format(1e9, prefix+string([]byte{byte(b)}))
				format(1e9, "x"+prefix+string([]byte{byte(b)})+"rest%Y")
			}
		}
		for _, s := range []string{"", "%", "abc%", "%E", "%O", "%E%", "%%%", "!", "!%", "!%c %Z %z", "a\x00b%Y", "%Ez\x00abc", "%é"} {
			format(0, s)
		}
		for _, u := range []int64{math.MinInt64, -1 << 57, -67768040609740800, 0, 67767976233532800, 67768036191676800, 1 << 57, math.MaxInt64} {
			for _, d := range []int64{-86400, -50400, -39600, -36000, -32400, -18000, -14400, -3600, -1, 0, 1, 3600, 18000, 32400, 36000, 39600, 86400} {
				format(u+d, all)
				cases = append(cases, fmt.Sprintf("S %d", u+d))
			}
		}
		years := []int64{minYear, minYear + 1, -10000, -1900, -401, -400, -101, -100, -99, -4, -1, 0, 1, 4, 99, 100, 400,
			9999, 10000, 1<<31 - 1, 1 << 31, maxYear - 1, maxYear}
		for y := int64(1968); y < 2060; y++ {
			years = append(years, y)
		}
		for _, y := range years {
			for d := int64(-5); d < 7; d++ {
				format(daysFromCivil(y, 1, d)*secsPerDay+43200, all)
			}
		}
		for dst := -1; dst <= 1; dst++ {
			join := func(year, month, day, hour, min, sec int64) {
				cases = append(cases, fmt.Sprint("J ", year, month, day, hour, min, sec, dst))
			}
			for _, y := range []int64{minYear - 1, minYear, minYear + 1, -1, 0, 1, 1969, 1970, 1<<31 - 1, maxYear - 1, maxYear, maxYear + 1, math.MinInt64, math.MaxInt64} {
				for _, m := range []int64{-11, 0, 1, 2, 12, 13, 14} {
					for _, d := range []int64{-31, -1, 0, 1, 28, 29, 30, 31, 32, 60} {
						join(y, m, d, 0, 0, 0)
						join(y, m, d, 23, 59, 59)
					}
				}
			}
			for _, limit := range []int64{math.MinInt32, math.MaxInt32, math.MinInt64, math.MaxInt64} {
				for d := int64(-2); d <= 2; d++ {
					n := limit + d
					join(2000, n, 1, 0, 0, 0)
					join(2000, 1, n, 0, 0, 0)
					join(2000, 1, 1, n, 0, 0)
					join(2000, 1, 1, 0, n, 0)
					join(2000, 1, 1, 0, 0, n)
					join(n, n, n, n, n, n)
					join(2000, n, n, n, n, n)
					join(maxYear, 1, n, n, n, n)
					join(minYear, 1, n, n, n, n)
				}
			}
			for h := range int64(48) {
				join(1969, 12, 31, h, 0, -1)
			}
			for _, day := range [][3]int64{
				{2021, 3, 14}, {2021, 11, 7}, {2021, 3, 28}, {2021, 10, 31}, {2021, 4, 4}, {2021, 10, 3},
				{2011, 12, 30}, {1883, 11, 18}, {1968, 2, 18}, {1971, 10, 31}, {1945, 8, 14}, {1951, 5, 6}, {1951, 9, 9}, {2090, 3, 12},
			} {
				for min := int64(0); min < 24*60; min += 20 {
					join(day[0], day[1], day[2], 0, min, 0)
				}
			}
		}
		t.Run(zone, func(t *testing.T) {
			t.Parallel()
			compare(t, zone, cases)
		})
	}
}
