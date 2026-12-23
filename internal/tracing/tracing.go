// Package tracing sets up OpenTelemetry with the Cloud Trace exporter and
// gives the rest of TradingFloor a small helper for spans. Without Setup the
// global provider is a no-op, so tests and local runs pay nothing.
package tracing

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// Setup exports every span over OTLP to Google Cloud's Telemetry API (Cloud
// Trace), authenticated as the service account; call the returned function
// on shutdown.
func Setup(ctx context.Context, project, service string) (func(context.Context) error, error) {
	ts, err := google.DefaultTokenSource(ctx, "https://www.googleapis.com/auth/cloud-platform")
	if err != nil {
		return nil, err
	}
	exp, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpoint("telemetry.googleapis.com"),
		otlptracehttp.WithURLPath("/v1/traces"), otlptracehttp.WithHTTPClient(oauth2.NewClient(ctx, ts)))
	if err != nil {
		return nil, err
	}
	res := resource.NewSchemaless(attribute.String("gcp.project_id", project), attribute.String("service.name", service))
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exp), sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.AlwaysSample()))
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
