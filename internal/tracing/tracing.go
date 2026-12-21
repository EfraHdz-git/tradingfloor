// Package tracing sets up OpenTelemetry with the Cloud Trace exporter and
// gives the rest of TradingBud a small helper for spans. Without Setup the
// global provider is a no-op, so tests and local runs pay nothing.
package tracing

import (
	"context"

	texporter "github.com/GoogleCloudPlatform/opentelemetry-operations-go/exporter/trace"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// Setup exports every span to Cloud Trace; call the returned function on shutdown.
func Setup(ctx context.Context, project string) (func(context.Context) error, error) {
	exp, err := texporter.New(texporter.WithProjectID(project))
	if err != nil {
		return nil, err
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exp), sdktrace.WithSampler(sdktrace.AlwaysSample()))
	otel.SetTracerProvider(tp)
	return tp.Shutdown, nil
}

// Start opens a span named name under ctx's span.
func Start(ctx context.Context, name string, kv ...attribute.KeyValue) (context.Context, trace.Span) {
	return otel.Tracer("tradingbud").Start(ctx, name, trace.WithAttributes(kv...))
}

// End records err (if any) on the span and ends it.
func End(span trace.Span, err error) {
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.End()
}

// TraceID is ctx's trace id (empty when not traced).
func TraceID(ctx context.Context) string {
	sc := trace.SpanContextFromContext(ctx)
	if !sc.HasTraceID() {
		return ""
	}
	return sc.TraceID().String()
}

// Attribute helpers.
func S(k, v string) attribute.KeyValue     { return attribute.String(k, v) }
func I(k string, v int) attribute.KeyValue { return attribute.Int(k, v) }
func F(k string, v float64) attribute.KeyValue {
	return attribute.Float64(k, v)
}
func B(k string, v bool) attribute.KeyValue { return attribute.Bool(k, v) }
