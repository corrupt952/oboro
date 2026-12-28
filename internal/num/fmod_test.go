package num

import (
	"math"
	"math/rand"
	"testing"
)

func TestFmod(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	sp := []float64{0, math.Copysign(0, -1), 1, -1, 3, 0.1, 7, 5e-324, 1e-310, 2.2250738585072014e-308, 1 << 53, 1<<53 - 1,
		math.MaxFloat64, math.Inf(1), math.Inf(-1), math.NaN()}
	chk := func(a, b float64) {
		g, w := Fmod(a, b), math.Mod(a, b)
		if math.Float64bits(g) != math.Float64bits(w) && !(g != g && w != w) {
			t.Fatalf("Fmod(%v,%v)=%v want %v", a, b, g, w)
		}
	}
	for _, a := range sp {
		for _, b := range sp {
			chk(a, b)
		}
	}
	rounds := 2000000
	if testing.Short() {
		rounds = 50000
	}
	for i := 0; i < rounds; i++ {
		a := math.Float64frombits(r.Uint64())
		b := math.Float64frombits(r.Uint64())
		chk(a, b)
		b = math.Ldexp(r.NormFloat64(), -r.Intn(60)) * a
		chk(a, b)
		n := float64(r.Intn(1 << 30))
		c := r.Float64()
		chk(n*c, c)
		chk(math.Nextafter(n*c, 0), c)
	}
}
