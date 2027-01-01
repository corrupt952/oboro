package meter_test

import (
	"testing"

	"github.com/corrupt952/oboro"
	"github.com/corrupt952/oboro/meter"
)

func TestMeasureLua(t *testing.T) {
	g := oboro.New()
	defer g.Close()
	fn, err := g.Load("local x = ...; return x * 2", "=double")
	if err != nil {
		t.Fatal(err)
	}

	r := &meter.Recorder{Every: 1, Emit: meter.Trace}
	run := meter.BindTrace(fn, r)
	_, err = run(t.Context(), 21)
	for _, e := range r.Recent() {
		t.Logf("call=%d elapsed=%s failed=%t", e.Sequence, e.Elapsed, e.Failed)
	}
	if err != nil {
		t.Fatal(err)
	}
}
