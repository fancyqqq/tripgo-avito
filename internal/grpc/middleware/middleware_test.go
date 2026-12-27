package middleware

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestInterceptorsTraceLogAndMeasureAllResults(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		err    error
		panics bool
		code   codes.Code
		level  string
	}{
		{name: "success", code: codes.OK, level: "INFO"},
		{name: "failure", err: errors.New("private storage failure"), code: codes.Internal, level: "ERROR"},
		{name: "panic", panics: true, code: codes.Internal, level: "ERROR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			reader := sdkmetric.NewManualReader()
			meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			t.Cleanup(func() { _ = meterProvider.Shutdown(ctx) })
			exporter := tracetest.NewInMemoryExporter()
			tracerProvider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
			t.Cleanup(func() { _ = tracerProvider.Shutdown(ctx) })
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, nil))
			interceptors, err := Interceptors(logger, meterProvider.Meter("test"), tracerProvider.Tracer("test"), propagation.TraceContext{})
			if err != nil {
				t.Fatal(err)
			}
			parent := trace.NewSpanContext(trace.SpanContextConfig{
				TraceID: trace.TraceID{1, 2, 3}, SpanID: trace.SpanID{4, 5, 6}, TraceFlags: trace.FlagsSampled,
			})
			carrier := propagation.MapCarrier{}
			propagation.TraceContext{}.Inject(trace.ContextWithSpanContext(ctx, parent), carrier)
			ctx = metadata.NewIncomingContext(ctx, metadata.New(carrier))
			info := &grpc.UnaryServerInfo{FullMethod: "/tripgo.trip.v1.TripService/GetTrip"}
			handler := grpc.UnaryHandler(func(ctx context.Context, request any) (any, error) {
				if trace.SpanContextFromContext(ctx).TraceID() != parent.TraceID() {
					t.Error("incoming trace context lost")
				}
				if tc.panics {
					panic("private panic details")
				}
				return request, tc.err
			})
			for i := len(interceptors) - 1; i >= 0; i-- {
				next, interceptor := handler, interceptors[i]
				handler = func(ctx context.Context, request any) (any, error) { return interceptor(ctx, request, info, next) }
			}
			_, err = handler(ctx, "request")
			if status.Code(err) != tc.code {
				t.Fatalf("code = %s, want %s", status.Code(err), tc.code)
			}
			var record map[string]any
			if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
				t.Fatalf("expected one JSON log: %v; %s", err, logs.String())
			}
			if record["level"] != tc.level || record["rpc.method"] != info.FullMethod || record["rpc.grpc.status_code"] != tc.code.String() {
				t.Errorf("unexpected log: %s", logs.String())
			}
			if tc.code == codes.Internal && record["error"] == nil {
				t.Error("original error missing in log")
			}
			spans := exporter.GetSpans()
			if len(spans) != 1 || spans[0].Parent.SpanID() != parent.SpanID() || spans[0].SpanKind != trace.SpanKindServer {
				t.Fatalf("unexpected spans: %+v", spans)
			}
			if tc.code != codes.OK && spans[0].Status.Code != otelcodes.Error {
				t.Errorf("span did not record failure: %+v", spans[0].Status)
			}
			assertDuration(t, ctx, reader, info.FullMethod, tc.code)
		})
	}
}

func assertDuration(t *testing.T, ctx context.Context, reader *sdkmetric.ManualReader, method string, code codes.Code) {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &collected); err != nil {
		t.Fatal(err)
	}
	if len(collected.ScopeMetrics) != 1 || len(collected.ScopeMetrics[0].Metrics) != 1 {
		t.Fatalf("unexpected metrics: %+v", collected)
	}
	metric := collected.ScopeMetrics[0].Metrics[0]
	histogram, ok := metric.Data.(metricdata.Histogram[float64])
	if !ok || metric.Name != "rpc.server.duration" || metric.Unit != "s" || len(histogram.DataPoints) != 1 {
		t.Fatalf("unexpected histogram: %+v", metric)
	}
	point := histogram.DataPoints[0]
	methodAttr, _ := point.Attributes.Value(attribute.Key("rpc.method"))
	codeAttr, _ := point.Attributes.Value(attribute.Key("rpc.grpc.status_code"))
	if point.Count != 1 || point.Sum < 0 || methodAttr.AsString() != method || codeAttr.AsInt64() != int64(code) {
		t.Errorf("unexpected duration: %+v", point)
	}
}

func TestMetadataCarrier(t *testing.T) {
	t.Parallel()
	carrier := metadataCarrier(metadata.MD{})
	carrier.Set("traceparent", "value")
	if carrier.Get("traceparent") != "value" || carrier.Get("missing") != "" {
		t.Errorf("unexpected carrier: %v", carrier)
	}
	keys := carrier.Keys()
	if len(keys) != 1 || keys[0] != "traceparent" {
		t.Errorf("unexpected keys: %v", keys)
	}
}
