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
	duration  metric.Float64Histogram
}

func NewEventMetrics(meter metric.Meter) (*EventMetrics, error) {
	published, err := meter.Int64Counter("tripgo.events.published", metric.WithUnit("{event}"))
	if err != nil {
		return nil, fmt.Errorf("create published events counter: %w", err)
	}
	duration, err := meter.Float64Histogram("messaging.publish.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("create publish duration histogram: %w", err)
	}
	return &EventMetrics{published: published, duration: duration}, nil
}

func (m *EventMetrics) EventPublished(ctx context.Context, topic, eventType, result string, duration time.Duration) {
	m.published.Add(ctx, 1, metric.WithAttributes(attribute.String("event_type", eventType), attribute.String("result", result)))
	m.duration.Record(ctx, duration.Seconds(), metric.WithAttributes(attribute.String("messaging.destination.name", topic)))
}
