package telemetry

import (
	"context"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

type StaleCheckMetrics struct {
	checks metric.Int64Counter
	rows   metric.Int64Histogram
}

func NewStaleCheckMetrics(meter metric.Meter) (*StaleCheckMetrics, error) {
	checks, err := meter.Int64Counter("tripgo.stale_checks", metric.WithUnit("{trip}"))
	if err != nil {
		return nil, fmt.Errorf("create stale checks counter: %w", err)
	}
	rows, err := meter.Int64Histogram("tripgo.stale_checks.rows_read", metric.WithUnit("{row}"))
	if err != nil {
		return nil, fmt.Errorf("create stale scan rows histogram: %w", err)
	}
	return &StaleCheckMetrics{checks: checks, rows: rows}, nil
}

func (m *StaleCheckMetrics) StaleChecked(ctx context.Context, result string) {
	m.checks.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
}

func (m *StaleCheckMetrics) RowsRead(ctx context.Context, rows int) {
	m.rows.Record(ctx, int64(rows))
}
