package telemetry_test

import (
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/fancyqqq/tripgo-avito/internal/infra/telemetry"
)

func TestCommandResultsAndLagMetrics(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = provider.Shutdown(ctx) })
	metrics, err := telemetry.NewCommandMetrics(provider.Meter("test"))
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range []string{"ok", "duplicate", "dlq"} {
		metrics.CommandConsumed(ctx, result)
	}
	metrics.ConsumerLag(ctx, 10)
	metrics.ConsumerLag(ctx, 0)
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &collected); err != nil {
		t.Fatal(err)
	}
	if len(collected.ScopeMetrics) != 1 || len(collected.ScopeMetrics[0].Metrics) != 2 {
		t.Fatalf("unexpected metrics: %+v", collected)
	}
	for _, metric := range collected.ScopeMetrics[0].Metrics {
		switch metric.Name {
		case "tripgo.commands.consumed":
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok || !sum.IsMonotonic || len(sum.DataPoints) != 3 {
				t.Fatalf("unexpected counter: %+v", metric)
			}
			seen := make(map[string]bool)
			for _, point := range sum.DataPoints {
				result, _ := point.Attributes.Value(attribute.Key("result"))
				if point.Value != 1 || point.Attributes.Len() != 1 {
					t.Errorf("unexpected result: %+v", point)
				}
				seen[result.AsString()] = true
			}
			if !seen["ok"] || !seen["duplicate"] || !seen["dlq"] {
				t.Errorf("missing results: %v", seen)
			}
		case "tripgo.consumer.lag":
			gauge, ok := metric.Data.(metricdata.Gauge[int64])
			if !ok || len(gauge.DataPoints) != 1 || gauge.DataPoints[0].Value != 0 || gauge.DataPoints[0].Attributes.Len() != 0 {
				t.Errorf("unexpected lag: %+v", metric)
			}
		default:
			t.Errorf("unexpected metric: %s", metric.Name)
		}
	}
}
