package push

import (
	"context"
	"fmt"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func clientInterceptor(meter metric.Meter, tracer trace.Tracer, propagator propagation.TextMapPropagator) (grpc.UnaryClientInterceptor, error) {
	duration, err := meter.Float64Histogram("rpc.client.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("create RPC client duration histogram: %w", err)
	}
	return func(ctx context.Context, method string, request, response any, conn *grpc.ClientConn, next grpc.UnaryInvoker, options ...grpc.CallOption) error {
		ctx, span := tracer.Start(ctx, strings.TrimPrefix(method, "/"), trace.WithSpanKind(trace.SpanKindClient),
			trace.WithAttributes(attribute.String("rpc.system", "grpc"), attribute.String("rpc.method", method)))
		defer span.End()
		md, _ := metadata.FromOutgoingContext(ctx)
		md = md.Copy()
		carrier := propagation.MapCarrier{}
		propagator.Inject(ctx, carrier)
		for key, value := range carrier {
			md.Set(key, value)
		}
		ctx = metadata.NewOutgoingContext(ctx, md)
		start := time.Now()
		err := next(ctx, method, request, response, conn, options...)
		code := status.Code(err)
		duration.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(
			attribute.String("rpc.method", method), attribute.Int("rpc.grpc.status_code", int(code)),
		))
		span.SetAttributes(attribute.Int("rpc.grpc.status_code", int(code)))
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, code.String())
		}
		return err
	}, nil
}
