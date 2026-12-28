package num

import (
	"math"
	"runtime"
)

// Invalid NaN from 0/0 is negative on x86 and positive on arm64/others.
const invalidNeg = runtime.GOARCH == "amd64" || runtime.GOARCH == "386"

func Invalid() float64 {
	if invalidNeg {
		return math.Float64frombits(0xfff8 << 48)
	}
	return math.Float64frombits(0x7ff8 << 48)
}
