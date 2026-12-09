package middleware

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/fancyqqq/tripgo-avito/internal/grpc/domainerror"
)

func Interceptors(logger *slog.Logger, meter metric.Meter, tracer trace.Tracer, propagator propagation.TextMapPropagator) ([]grpc.UnaryServerInterceptor, error) {
	duration, err := meter.Float64Histogram("rpc.server.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("create RPC duration histogram: %w", err)
	}
	return []grpc.UnaryServerInterceptor{
		tracing(tracer, propagator),
		mapErrors,
		logging(logger),
		metrics(duration),
		recoverPanic,
	}, nil
}

func mapErrors(ctx context.Context, request any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
	response, err := next(ctx, request)
	return response, domainerror.Status(err)
}

func recoverPanic(ctx context.Context, request any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (response any, err error) {
	defer func() {
		if p := recover(); p != nil {
			response = nil
			err = fmt.Errorf("panic: %v\n%s", p, debug.Stack())
		}
	}()
	return next(ctx, request)
}

func logging(logger *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, request any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		start := time.Now()
		response, err := next(ctx, request)
		code := status.Code(domainerror.Status(err))
		level := slog.LevelInfo
		attrs := []slog.Attr{
			slog.String("rpc.method", info.FullMethod),
			slog.String("rpc.grpc.status_code", code.String()),
			slog.Float64("duration_ms", float64(time.Since(start).Microseconds())/1000),
		}
		if code == codes.Internal {
			level = slog.LevelError
			attrs = append(attrs, slog.Any("error", err))
		}
		logger.LogAttrs(ctx, level, "grpc request", attrs...)
		return response, err
	}
}

func metrics(duration metric.Float64Histogram) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, request any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		start := time.Now()
		response, err := next(ctx, request)
		duration.Record(ctx, time.Since(start).Seconds(), metric.WithAttributes(
			attribute.String("rpc.method", info.FullMethod),
			attribute.Int("rpc.grpc.status_code", int(status.Code(domainerror.Status(err)))),
		))
		return response, err
	}
}

func tracing(tracer trace.Tracer, propagator propagation.TextMapPropagator) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, request any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		md, _ := metadata.FromIncomingContext(ctx)
		ctx = propagator.Extract(ctx, metadataCarrier(md))
		ctx, span := tracer.Start(ctx, strings.TrimPrefix(info.FullMethod, "/"), trace.WithSpanKind(trace.SpanKindServer),
			trace.WithAttributes(attribute.String("rpc.system", "grpc"), attribute.String("rpc.method", info.FullMethod)))
		defer span.End()
		response, err := next(ctx, request)
		code := status.Code(err)
		span.SetAttributes(attribute.Int("rpc.grpc.status_code", int(code)))
		if err != nil {
			span.SetStatus(otelcodes.Error, code.String())
		}
		return response, err
	}
}

type metadataCarrier metadata.MD

func (c metadataCarrier) Get(key string) string {
	values := metadata.MD(c).Get(key)
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func (c metadataCarrier) Set(key, value string) {
	metadata.MD(c).Set(key, value)
}

func (c metadataCarrier) Keys() []string {
	keys := make([]string, 0, len(c))
	for key := range c {
		keys = append(keys, key)
	}
	return keys
}
