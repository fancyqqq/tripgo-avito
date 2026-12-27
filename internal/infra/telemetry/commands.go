package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type CommandMetrics struct {
	publishMetrics
	consumed metric.Int64Counter
	lag      metric.Int64Gauge
}

func NewCommandMetrics(meter metric.Meter) (*CommandMetrics, error) {
	consumed, err := meter.Int64Counter("tripgo.commands.consumed", metric.WithUnit("{command}"))
	if err != nil {
		return nil, fmt.Errorf("create commands counter: %w", err)
	}
	lag, err := meter.Int64Gauge("tripgo.consumer.lag", metric.WithUnit("{message}"))
	if err != nil {
		return nil, fmt.Errorf("create consumer lag gauge: %w", err)
	}
	publish, err := newPublishMetrics(meter)
	if err != nil {
		return nil, err
	}
	return &CommandMetrics{consumed: consumed, lag: lag, publishMetrics: publish}, nil
}

func (m *CommandMetrics) CommandConsumed(ctx context.Context, result string) {
	m.consumed.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
}

func (m *CommandMetrics) ConsumerLag(ctx context.Context, lag int64) {
	m.lag.Record(ctx, lag)
}
