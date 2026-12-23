package positions

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/fancyqqq/tripgo-avito/internal/model"
)

type ScannerConfig struct {
	CheckInterval time.Duration
	StaleAfter    time.Duration
	BatchSize     int
}

type Scanner struct {
	config    ScannerConfig
	trips     staleTrips
	queue     positionQueue
	metrics   scanMetrics
	tracer    trace.Tracer
	logger    *slog.Logger
	newTicker func(time.Duration) Ticker
	mu        sync.Mutex
	started   bool
	closed    bool
	cancel    context.CancelFunc
	done      chan struct{}
}

func NewScanner(cfg ScannerConfig, trips staleTrips, queue positionQueue, metrics scanMetrics, tracer trace.Tracer, logger *slog.Logger, newTicker func(time.Duration) Ticker) (*Scanner, error) {
	if cfg.CheckInterval <= 0 || cfg.StaleAfter <= 0 || cfg.BatchSize <= 0 {
		return nil, fmt.Errorf("position scan interval, stale threshold and batch size must be positive")
	}
	if trips == nil || queue == nil || metrics == nil || tracer == nil || logger == nil || newTicker == nil {
		return nil, fmt.Errorf("position scanner dependencies must not be nil")
	}
	return &Scanner{
		config: cfg, trips: trips, queue: queue, metrics: metrics, tracer: tracer, logger: logger,
		newTicker: newTicker, done: make(chan struct{}),
	}, nil
}

func (s *Scanner) run(ctx context.Context, ticker Ticker) {
	s.logger.InfoContext(ctx, "position scanner started", "check_interval", s.config.CheckInterval, "stale_after", s.config.StaleAfter, "batch_size", s.config.BatchSize)
	defer s.finish(ctx, ticker)
	ticks := ticker.C()
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ticks:
			if !ok || ctx.Err() != nil {
				return
			}
			s.scan(ctx)
		}
	}
}

func (s *Scanner) scan(ctx context.Context) {
	ctx, span := s.tracer.Start(ctx, "positions.scan")
	defer span.End()
	var rowsRead int
	defer func() {
		span.SetAttributes(attribute.Int("trips.count", rowsRead))
		s.metrics.RowsRead(ctx, rowsRead)
	}()

	var after *model.StaleTripCursor
	for ctx.Err() == nil {
		trips, err := s.trips.ListStale(ctx, s.config.StaleAfter, s.config.BatchSize, after)
		if err != nil {
			s.fail(ctx, span, "stale trip scan failed", err)
			return
		}
		rowsRead += len(trips)
		if !s.enqueueBatch(ctx, span, trips) || len(trips) < s.config.BatchSize {
			return
		}
		last := trips[len(trips)-1]
		after = &model.StaleTripCursor{LastActivityAt: last.LastActivityAt, TripID: last.TripID}
	}
}

func (s *Scanner) enqueueBatch(ctx context.Context, span trace.Span, trips []model.StaleTrip) bool {
	for _, trip := range trips {
		if ctx.Err() != nil {
			return false
		}
		result, err := s.queue.Enqueue(ctx, trip)
		if err != nil {
			s.fail(ctx, span, "enqueue stale trip failed", err)
			return false
		}
		if result == Replaced {
			s.metrics.StaleChecked(ctx, string(Queued))
			result = Dropped
		}
		s.metrics.StaleChecked(ctx, string(result))
		if result == Dropped {
			return false
		}
	}
	return true
}

func (s *Scanner) fail(ctx context.Context, span trace.Span, message string, err error) {
	span.RecordError(err)
	span.SetStatus(codes.Error, message)
	if ctx.Err() == nil {
		s.logger.WarnContext(ctx, message, "error", err)
	}
}
