package push

import (
	"context"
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

	pushv1 "github.com/fancyqqq/tripgo-avito/internal/generated/push/v1"
)

func TestGRPCClientTelemetryAndTracePropagation(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	reader := sdkmetric.NewManualReader()
	meterProvider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = meterProvider.Shutdown(ctx) })
	recorder := tracetest.NewSpanRecorder()
	tracerProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = tracerProvider.Shutdown(ctx) })
	tracer := tracerProvider.Tracer("test")
	interceptor, err := clientInterceptor(meterProvider.Meter("test"), tracer, propagation.TraceContext{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, parent := tracer.Start(ctx, "positions.request")
	defer parent.End()
	originalMetadata := metadata.Pairs("x-correlation", "kept", "traceparent", "old-value")
	ctx = metadata.NewOutgoingContext(ctx, originalMetadata)
	codesToCheck := []codes.Code{codes.OK, codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted}
	for _, code := range codesToCheck {
		var remote trace.SpanContext
		err := interceptor(ctx, pushv1.PushService_SendPush_FullMethodName, &pushv1.SendPushRequest{}, &pushv1.SendPushResponse{}, nil,
			func(ctx context.Context, method string, _, _ any, _ *grpc.ClientConn, _ ...grpc.CallOption) error {
				md, _ := metadata.FromOutgoingContext(ctx)
				if method != pushv1.PushService_SendPush_FullMethodName || md.Get("x-correlation")[0] != "kept" {
					t.Errorf("method or metadata lost: %s %v", method, md)
				}
				carrier := propagation.MapCarrier{"traceparent": md.Get("traceparent")[0]}
				remote = trace.SpanContextFromContext(propagation.TraceContext{}.Extract(ctx, carrier))
				return status.Error(code, "push response")
			})
		if status.Code(err) != code {
			t.Fatalf("code changed: %v", err)
		}
		spans := recorder.Ended()
		client := spans[len(spans)-1]
		if client.SpanKind() != trace.SpanKindClient || client.Name() != "tripgo.push.v1.PushService/SendPush" ||
			client.Parent().SpanID() != parent.SpanContext().SpanID() || remote.TraceID() != client.SpanContext().TraceID() ||
			remote.SpanID() != client.SpanContext().SpanID() || !remote.IsRemote() {
			t.Error("client span or propagated context does not match")
		}
		if code != codes.OK && (client.Status().Code != otelcodes.Error || len(client.Events()) != 1) {
			t.Error("RPC error missing in span")
		}
	}
	if originalMetadata.Get("traceparent")[0] != "old-value" {
		t.Error("caller metadata was mutated")
	}
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &collected); err != nil {
		t.Fatal(err)
	}
	if len(collected.ScopeMetrics) != 1 || len(collected.ScopeMetrics[0].Metrics) != 1 {
		t.Fatalf("unexpected metrics: %+v", collected)
	}
	metric := collected.ScopeMetrics[0].Metrics[0]
	histogram, ok := metric.Data.(metricdata.Histogram[float64])
	if !ok || metric.Name != "rpc.client.duration" || metric.Unit != "s" || len(histogram.DataPoints) != len(codesToCheck) {
		t.Fatalf("unexpected histogram: %+v", metric)
	}
	seen := make(map[int64]bool)
	for _, point := range histogram.DataPoints {
		method, _ := point.Attributes.Value(attribute.Key("rpc.method"))
		code, _ := point.Attributes.Value(attribute.Key("rpc.grpc.status_code"))
		if point.Count != 1 || point.Sum < 0 || method.AsString() != pushv1.PushService_SendPush_FullMethodName {
			t.Errorf("unexpected duration: %+v", point)
		}
		seen[code.AsInt64()] = true
	}
	for _, code := range codesToCheck {
		if !seen[int64(code)] {
			t.Errorf("missing metric for %s", code)
		}
	}
}
