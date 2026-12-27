package telemetry

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type EventMetrics struct {
	published metric.Int64Counter
	publishMetrics
}

type publishMetrics struct {
	duration metric.Float64Histogram
}

func NewEventMetrics(meter metric.Meter) (*EventMetrics, error) {
	published, err := meter.Int64Counter("tripgo.events.published", metric.WithUnit("{event}"))
	if err != nil {
		return nil, fmt.Errorf("create published events counter: %w", err)
	}
	publish, err := newPublishMetrics(meter)
	if err != nil {
		return nil, err
	}
	return &EventMetrics{published: published, publishMetrics: publish}, nil
}

func newPublishMetrics(meter metric.Meter) (publishMetrics, error) {
	duration, err := meter.Float64Histogram("messaging.publish.duration", metric.WithUnit("s"))
	if err != nil {
		return publishMetrics{}, fmt.Errorf("create publish duration histogram: %w", err)
	}
	return publishMetrics{duration: duration}, nil
}

func (m *EventMetrics) EventPublished(ctx context.Context, topic, eventType, result string, duration time.Duration) {
	m.published.Add(ctx, 1, metric.WithAttributes(attribute.String("event_type", eventType), attribute.String("result", result)))
	m.PublishDuration(ctx, topic, duration)
}

func (m publishMetrics) PublishDuration(ctx context.Context, topic string, duration time.Duration) {
	m.duration.Record(ctx, duration.Seconds(), metric.WithAttributes(attribute.String("messaging.destination.name", topic)))
}
