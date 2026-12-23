package telemetry_test

import (
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/fancyqqq/tripgo-avito/internal/infra/telemetry"
)

func TestEventMetrics(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(ctx) })
	meter := provider.Meter("test")
	commands, err := telemetry.NewCommandMetrics(meter)
	if err != nil {
		t.Fatal(err)
	}
	commands.PublishDuration(ctx, "custom.dlq", 125*time.Millisecond)
	metrics, err := telemetry.NewEventMetrics(meter)
	if err != nil {
		t.Fatal(err)
	}
	metrics.EventPublished(ctx, "trip.events.v1", "trip.completed", "ok", 250*time.Millisecond)
	metrics.EventPublished(ctx, "trip.events.v1", "trip.completed", "error", 500*time.Millisecond)
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &collected); err != nil {
		t.Fatal(err)
	}
	if len(collected.ScopeMetrics) != 1 || len(collected.ScopeMetrics[0].Metrics) != 2 {
		t.Fatalf("unexpected metrics: %+v", collected)
	}
	for _, metric := range collected.ScopeMetrics[0].Metrics {
		switch metric.Name {
		case "tripgo.events.published":
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok || !sum.IsMonotonic || len(sum.DataPoints) != 2 {
				t.Fatalf("unexpected event counts: %+v", metric)
			}
			seen := make(map[string]bool)
			for _, point := range sum.DataPoints {
				eventType, _ := point.Attributes.Value(attribute.Key("event_type"))
				result, _ := point.Attributes.Value(attribute.Key("result"))
				if point.Value != 1 || eventType.AsString() != "trip.completed" || point.Attributes.Len() != 2 {
					t.Errorf("unexpected counter: %+v", point)
				}
				seen[result.AsString()] = true
			}
			if !seen["ok"] || !seen["error"] {
				t.Errorf("publish results missing: %v", seen)
			}
		case "messaging.publish.duration":
			histogram, ok := metric.Data.(metricdata.Histogram[float64])
			if !ok || metric.Unit != "s" || len(histogram.DataPoints) != 2 {
				t.Fatalf("unexpected publish duration: %+v", metric)
			}
			expected := map[string]struct {
				count uint64
				sum   float64
			}{"trip.events.v1": {2, 0.75}, "custom.dlq": {1, 0.125}}
			for _, point := range histogram.DataPoints {
				topic, _ := point.Attributes.Value(attribute.Key("messaging.destination.name"))
				want, found := expected[topic.AsString()]
				if !found || point.Count != want.count || point.Sum != want.sum || point.Attributes.Len() != 1 {
					t.Errorf("unexpected duration: %+v", point)
				}
				delete(expected, topic.AsString())
			}
		default:
			t.Errorf("unexpected metric: %s", metric.Name)
		}
	}
}
