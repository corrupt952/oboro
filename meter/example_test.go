package meter_test

import (
	"fmt"

	"github.com/corrupt952/oboro"
	"github.com/corrupt952/oboro/meter"
)

func ExampleBind() {
	g := oboro.New()
	defer g.Close()
	fn, err := g.Load("local n = ...; return n * 2", "=double")
	if err != nil {
		panic(err)
	}
	r := &meter.Recorder{Every: 2}
	run := meter.Bind(fn, r)
	for i := 1; i <= 4; i++ {
		if _, err := run(i); err != nil {
			panic(err)
		}
	}
	fmt.Printf("calls=%d samples=%d\n", r.Stats().Calls, r.Stats().Samples)
	// Output:
	// calls=4 samples=2
}
