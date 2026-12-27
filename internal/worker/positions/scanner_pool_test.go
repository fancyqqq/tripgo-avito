package positions_test

import (
	"context"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.uber.org/mock/gomock"

	"github.com/fancyqqq/tripgo-avito/internal/model"
	"github.com/fancyqqq/tripgo-avito/internal/worker/positions"
)

func TestScannerRepeatedTicksDeduplicateAndDropWithoutBlocking(t *testing.T) {
	t.Parallel()
	pool := newFixture(t, poolConfig(1, 1), nil)
	f := newScannerFixtureWithQueue(t, nil, pool.pool)
	first, second := candidate(), candidate()
	finished := make(chan struct{}, 2)
	f.metrics.EXPECT().RowsRead(gomock.Any(), 2).Times(2)
	f.trips.EXPECT().ListStale(gomock.Any(), scannerConfig().StaleAfter, scannerConfig().BatchSize, nil).Return([]model.StaleTrip{first, second}, nil).Times(2)
	gomock.InOrder(
		f.metrics.EXPECT().StaleChecked(gomock.Any(), string(positions.Queued)),
		f.metrics.EXPECT().StaleChecked(gomock.Any(), string(positions.Dropped)).Do(func(context.Context, string) { finished <- struct{}{} }),
		f.metrics.EXPECT().StaleChecked(gomock.Any(), string(positions.Duplicate)),
		f.metrics.EXPECT().StaleChecked(gomock.Any(), string(positions.Dropped)).Do(func(context.Context, string) { finished <- struct{}{} }),
	)
	pool.metrics.EXPECT().RequestDropped(gomock.Any()).Times(2)
	pool.gateway.EXPECT().RequestPosition(gomock.Any(), first.TripID, first.DriverID).Return(nil)
	pool.metrics.EXPECT().RequestFinished(gomock.Any(), success, gomock.Any())
	startScanner(t, f, context.Background())
	for range 2 {
		tick(t, f.ticks)
		waitFor(t, finished)
	}
	stopScanner(t, f.scanner)
	if state := pool.pool.Snapshot(); state.QueueSize != 1 || state.Pending != 1 {
		t.Fatalf("queue after repeated ticks: %+v", state)
	}
	start(t, pool.pool, context.Background())
	shutdown(t, pool.pool)
}

func TestScannerCanRequeueCompletedRequestAndLinksWorkerSpans(t *testing.T) {
	t.Parallel()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	tracer := provider.Tracer("scanner-pool-test")
	pool := newFixture(t, poolConfig(1, 1), tracer)
	f := newScannerFixtureWithQueue(t, tracer, pool.pool)
	trip := candidate()
	scanDone, requestDone := make(chan struct{}, 2), make(chan struct{}, 2)
	f.trips.EXPECT().ListStale(gomock.Any(), scannerConfig().StaleAfter, scannerConfig().BatchSize, nil).Return([]model.StaleTrip{trip}, nil).Times(2)
	f.metrics.EXPECT().RowsRead(gomock.Any(), 1).Times(2)
	f.metrics.EXPECT().StaleChecked(gomock.Any(), string(positions.Queued)).Times(2).Do(func(context.Context, string) { scanDone <- struct{}{} })
	pool.gateway.EXPECT().RequestPosition(gomock.Any(), trip.TripID, trip.DriverID).Return(nil).Times(2)
	pool.metrics.EXPECT().RequestFinished(gomock.Any(), success, gomock.Any()).Times(2).Do(func(context.Context, string, time.Duration) { requestDone <- struct{}{} })
	start(t, pool.pool, context.Background())
	startScanner(t, f, context.Background())
	for range 2 {
		tick(t, f.ticks)
		waitFor(t, scanDone)
		waitFor(t, requestDone)
	}
	stopScanner(t, f.scanner)
	shutdown(t, pool.pool)
	assertScanLinks(t, recorder.Ended())
}

func assertScanLinks(t *testing.T, spans []sdktrace.ReadOnlySpan) {
	t.Helper()
	scans := make(map[string]bool)
	requests := make([]sdktrace.ReadOnlySpan, 0, 2)
	for _, span := range spans {
		switch span.Name() {
		case "positions.scan":
			scans[span.SpanContext().TraceID().String()] = true
		case "positions.request":
			requests = append(requests, span)
		}
	}
	if len(scans) != 2 || len(requests) != 2 {
		t.Fatalf("scan traces = %d, requests = %d", len(scans), len(requests))
	}
	for _, request := range requests {
		if request.Parent().IsValid() || len(request.Links()) != 1 {
			t.Fatalf("invalid worker span: %+v", request)
		}
		origin := request.Links()[0].SpanContext.TraceID().String()
		if !scans[origin] {
			t.Fatalf("worker linked to unknown scan %s", origin)
		}
		delete(scans, origin)
	}
}

func TestScannerReadsOnlyRequiredBatches(t *testing.T) {
	t.Parallel()
	const total = 250
	trips := make([]model.StaleTrip, total)
	for i := range trips {
		trips[i] = candidate()
		trips[i].TripID[0] = byte(i)
	}
	cfg := scannerConfig()
	cursor := func(i int) *model.StaleTripCursor {
		return &model.StaleTripCursor{LastActivityAt: trips[i].LastActivityAt, TripID: trips[i].TripID}
	}
	for _, tc := range []struct {
		name               string
		capacity, rowsRead int
	}{
		{"all three batches", total, total},
		{"first drop stops the scan", 50, 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := newFixture(t, poolConfig(1, tc.capacity), nil)
			f := newScannerFixtureWithQueue(t, nil, pool.pool)
			done := make(chan struct{})
			first := f.trips.EXPECT().ListStale(gomock.Any(), cfg.StaleAfter, 100, nil).Return(trips[:100], nil)
			if tc.capacity == total {
				gomock.InOrder(first,
					f.trips.EXPECT().ListStale(gomock.Any(), cfg.StaleAfter, 100, cursor(99)).Return(trips[100:200], nil),
					f.trips.EXPECT().ListStale(gomock.Any(), cfg.StaleAfter, 100, cursor(199)).Return(trips[200:], nil),
				)
			} else {
				pool.metrics.EXPECT().RequestDropped(gomock.Any())
				f.metrics.EXPECT().StaleChecked(gomock.Any(), string(positions.Dropped))
			}
			f.metrics.EXPECT().StaleChecked(gomock.Any(), string(positions.Queued)).Times(tc.capacity)
			f.metrics.EXPECT().RowsRead(gomock.Any(), tc.rowsRead).Do(func(context.Context, int) { close(done) })
			startScanner(t, f, context.Background())
			tick(t, f.ticks)
			waitFor(t, done)
			stopScanner(t, f.scanner)
			if state := pool.pool.Snapshot(); state.QueueSize != tc.capacity || state.Pending != tc.capacity {
				t.Fatalf("queue after scan = %+v, want %d trips", state, tc.capacity)
			}
		})
	}
}

func TestScannerEvictionCountsBothTripsAndStopsTick(t *testing.T) {
	t.Parallel()
	pool := newFixture(t, poolConfig(1, 2), nil)
	f := newScannerFixtureWithQueue(t, nil, pool.pool)
	middle, newest, oldest := candidate(), candidate(), candidate()
	newest.LastActivityAt = middle.LastActivityAt.Add(time.Minute)
	oldest.LastActivityAt = middle.LastActivityAt.Add(-time.Minute)
	finished := make(chan struct{}, 2)
	gomock.InOrder(
		f.trips.EXPECT().ListStale(gomock.Any(), scannerConfig().StaleAfter, 100, nil).Return([]model.StaleTrip{middle, newest}, nil),
		f.metrics.EXPECT().StaleChecked(gomock.Any(), string(positions.Queued)).Times(2),
		f.metrics.EXPECT().RowsRead(gomock.Any(), 2).Do(func(context.Context, int) { finished <- struct{}{} }),
		f.trips.EXPECT().ListStale(gomock.Any(), scannerConfig().StaleAfter, 100, nil).Return([]model.StaleTrip{oldest, middle, newest}, nil),
		f.metrics.EXPECT().StaleChecked(gomock.Any(), string(positions.Queued)),
		f.metrics.EXPECT().StaleChecked(gomock.Any(), string(positions.Dropped)),
		f.metrics.EXPECT().RowsRead(gomock.Any(), 3).Do(func(context.Context, int) { finished <- struct{}{} }),
	)
	pool.metrics.EXPECT().RequestDropped(gomock.Any())
	startScanner(t, f, context.Background())
	for range 2 {
		tick(t, f.ticks)
		waitFor(t, finished)
	}
	stopScanner(t, f.scanner)
	gomock.InOrder(
		pool.gateway.EXPECT().RequestPosition(gomock.Any(), oldest.TripID, oldest.DriverID),
		pool.gateway.EXPECT().RequestPosition(gomock.Any(), middle.TripID, middle.DriverID),
	)
	pool.metrics.EXPECT().RequestFinished(gomock.Any(), success, gomock.Any()).Times(2)
	start(t, pool.pool, context.Background())
	shutdown(t, pool.pool)
}
