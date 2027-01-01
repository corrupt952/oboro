package main

import (
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

func TestLookupTrace(t *testing.T) {
	rec, err := recordTrace(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	spans := rec.Ended()
	if len(spans) != 8 {
		t.Fatalf("got %d spans, want 8", len(spans))
	}
	root := spans[len(spans)-1]
	if root.Name() != "request" || root.Parent().IsValid() {
		t.Fatal("expected a request root span")
	}

	var directPCs []int64
	var failed trace.SpanContext
	for i, want := range []struct {
		name, event  string
		line         int
		lookups      []string
		lookup, call codes.Code
	}{
		{"pricing.preview", "lua.pcall.caught", 2, []string{"lookup.base_price"}, codes.Error, codes.Unset},
		{"pricing.calculate", "", 3, []string{"lookup.base_price"}, codes.Error, codes.Error},
		{"pricing.calculate", "pricing.retry", 3, []string{"lookup.base_price", "lookup.tax"}, codes.Unset, codes.Unset},
	} {
		count := len(want.lookups)
		lookups, call := spans[:count], spans[count]
		spans = spans[count+1:]
		if call.Name() != want.name || !call.Parent().Equal(root.SpanContext()) || call.Status().Code != want.call {
			t.Fatalf("call %d got %s (%v), want %s (%v)", i+1, call.Name(), call.Status().Code, want.name, want.call)
		}
		events := call.Events()
		if want.event == "" {
			if len(events) != 0 {
				t.Errorf("unexpected events on call %d: %v", i+1, events)
			}
		} else if len(events) != 1 || events[0].Name != want.event {
			t.Errorf("call %d got events %v, want %s", i+1, events, want.event)
		}
		attrs := attribute.NewSet(call.Attributes()...)
		attempt, ok := attrs.Value("pricing.attempt")
		if ok != (i > 0) || ok && attempt.AsInt64() != int64(i) {
			t.Errorf("unexpected attempt on call %d: %v", i+1, attempt)
		}
		if want.call == codes.Error {
			failed = call.SpanContext()
		}
		links := call.Links()
		if want.event == "pricing.retry" {
			if len(links) != 1 || !links[0].SpanContext.Equal(failed) {
				t.Error("retry must link to the failed calculation")
			}
		} else if len(links) != 0 {
			t.Errorf("unexpected links on call %d", i+1)
		}
		if seq, ok := attrs.Value("lua.call"); !ok || seq.AsInt64() != int64(i+1) {
			t.Errorf("call %d got sequence %v", i+1, seq)
		}
		if elapsed, ok := attrs.Value("lua.elapsed_ns"); !ok || elapsed.Type() != attribute.INT64 || elapsed.AsInt64() < 0 {
			t.Errorf("call %d missing elapsed time", i+1)
		}
		for j, lookup := range lookups {
			if lookup.Name() != want.lookups[j] || !lookup.Parent().Equal(call.SpanContext()) || lookup.Status().Code != want.lookup {
				t.Fatalf("unexpected lookup span %s for call %d", lookup.Name(), i+1)
			}
			host := attribute.NewSet(lookup.Attributes()...)
			if source, ok := host.Value("lua.source"); !ok || source.AsString() != "pricing" {
				t.Errorf("call %d got source %v", i+1, source)
			}
			if line, ok := host.Value("lua.line"); !ok || line.AsInt64() != int64(want.line) {
				t.Errorf("call %d got line %v, want %d", i+1, line, want.line)
			}
			pc, ok := host.Value("lua.pc")
			if !ok || pc.Type() != attribute.INT64 || pc.AsInt64() < 0 {
				t.Fatalf("call %d missing PC", i+1)
			}
			op, ok := host.Value("lua.op")
			if !ok || op.AsString() == "" {
				t.Errorf("call %d missing opcode", i+1)
			}
			if want.line == 3 {
				if op.AsString() != "CALL" {
					t.Errorf("line 3 got opcode %v", op)
				}
				directPCs = append(directPCs, pc.AsInt64())
			}
		}
	}
	if directPCs[0] != directPCs[1] || directPCs[1] == directPCs[2] {
		t.Fatalf("expected the same site on retry and a distinct second site, got PCs %v", directPCs)
	}
}
