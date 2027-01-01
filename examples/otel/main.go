package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"strings"

	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func main() {
	otlp := flag.Bool("otlp", false, "also export the trace over OTLP/HTTP")
	flag.Parse()

	ctx := context.Background()
	rec, err := recordTrace(ctx)
	if err != nil {
		log.Fatal(err)
	}
	printTrace(rec.Started())
	if *otlp {
		exporter, err := otlptracehttp.New(ctx)
		if err != nil {
			log.Fatal(err)
		}
		err = exporter.ExportSpans(ctx, rec.Ended())
		if err := errors.Join(err, exporter.Shutdown(ctx)); err != nil {
			log.Fatal(err)
		}
	}
}

func recordTrace(ctx context.Context) (*tracetest.SpanRecorder, error) {
	rec := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(rec),
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
	)
	err := demo(ctx, provider.Tracer("oboro-example"))
	return rec, errors.Join(err, provider.Shutdown(ctx))
}

func printTrace(spans []sdktrace.ReadWriteSpan) {
	depth := make(map[trace.SpanID]int)
	for _, span := range spans {
		level := depth[span.Parent().SpanID()]
		depth[span.SpanContext().SpanID()] = level + 1
		fmt.Printf("%s%s", strings.Repeat("  ", level), span.Name())
		if level == 0 {
			fmt.Printf(" trace_id=%s", span.SpanContext().TraceID())
		}
		if status := span.Status(); status.Description != "" {
			fmt.Printf(" error=%q", status.Description)
		}
		for _, event := range span.Events() {
			fmt.Printf(" event=%s", event.Name)
		}
		for _, attr := range span.Attributes() {
			fmt.Printf(" %s=%s", attr.Key, attr.Value)
		}
		fmt.Println()
	}
}
