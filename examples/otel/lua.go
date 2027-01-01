package main

import (
	"context"
	"errors"

	"github.com/corrupt952/oboro"
	"github.com/corrupt952/oboro/meter"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

func recordCall(ctx context.Context, event meter.Event) {
	span := trace.SpanFromContext(ctx)
	if !span.IsRecording() {
		return
	}
	span.SetAttributes(
		attribute.Int64("lua.call", int64(event.Sequence)),
		attribute.Int64("lua.elapsed_ns", event.Elapsed.Nanoseconds()),
	)
	if event.Failed {
		span.SetStatus(codes.Error, "Lua call failed")
	}
}

func recordCaller(span trace.Span, g *oboro.State) {
	if !span.IsRecording() {
		return
	}
	var frames [8]oboro.Frame
	for _, f := range frames[:oboro.Frames(g, frames[:])] {
		if f.Kind != oboro.KLuaFn {
			continue
		}
		span.SetAttributes(
			attribute.String("lua.source", f.Source),
			attribute.Int("lua.line", f.Line),
			attribute.Int("lua.pc", f.PC),
			attribute.String("lua.op", f.Op),
		)
		return
	}
}

func demo(ctx context.Context, tracer trace.Tracer) error {
	g := oboro.New(oboro.WithLibs(oboro.LibSafe))
	defer g.Close()

	missing := errors.New("price unavailable")
	prices := map[string]int{"tax": 2}
	names := map[string]string{"base": "lookup.base_price", "tax": "lookup.tax"}
	lookup := func(ctx context.Context, key string) (int, error) {
		name, ok := names[key]
		if !ok {
			name = "lookup"
		}
		_, span := tracer.Start(ctx, name)
		defer span.End()

		recordCaller(span, g)
		value, ok := prices[key]
		if !ok {
			span.SetStatus(codes.Error, missing.Error())
			return 0, missing
		}
		return value, nil
	}
	if err := g.Set("lookup", lookup); err != nil {
		return err
	}
	fn, err := g.Load(`local preview = ...
if preview then return pcall(lookup, "base") end
local base, tax = lookup("base"), lookup("tax")
return base + tax`, "=pricing")
	if err != nil {
		return err
	}

	ctx, request := tracer.Start(ctx, "request")
	defer request.End()
	run := meter.BindContext(fn, &meter.Recorder{Every: 1, Emit: recordCall})

	previewCtx, preview := tracer.Start(ctx, "pricing.preview")
	result, err := run(previewCtx, true)
	if err == nil && len(result) == 2 && !result[0].Truthy() {
		preview.AddEvent("lua.pcall.caught")
	}
	preview.End()
	if err != nil {
		return err
	}

	firstCtx, first := tracer.Start(ctx, "pricing.calculate",
		trace.WithAttributes(attribute.Int("pricing.attempt", 1)))
	_, err = run(firstCtx, false)
	first.End()
	if !errors.Is(err, missing) {
		return err
	}

	prices["base"] = 40
	retryCtx, retry := tracer.Start(ctx, "pricing.calculate",
		trace.WithAttributes(attribute.Int("pricing.attempt", 2)),
		trace.WithLinks(trace.Link{SpanContext: first.SpanContext()}))
	defer retry.End()
	retry.AddEvent("pricing.retry")
	_, err = run(retryCtx, false)
	return err
}
