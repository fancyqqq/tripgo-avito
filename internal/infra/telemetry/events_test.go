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
	metrics, err := telemetry.NewEventMetrics(provider.Meter("test"))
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
			if !ok || metric.Unit != "s" || len(histogram.DataPoints) != 1 {
				t.Fatalf("unexpected publish duration: %+v", metric)
			}
			point := histogram.DataPoints[0]
			topic, _ := point.Attributes.Value(attribute.Key("messaging.destination.name"))
			if point.Count != 2 || point.Sum != 0.75 || topic.AsString() != "trip.events.v1" || point.Attributes.Len() != 1 {
				t.Errorf("unexpected duration: %+v", point)
			}
		default:
			t.Errorf("unexpected metric: %s", metric.Name)
		}
	}
}
