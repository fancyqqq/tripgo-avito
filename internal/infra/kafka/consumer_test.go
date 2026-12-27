package kafka

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.uber.org/mock/gomock"
)

const (
	testCommandsTopic = "trip.commands.v1"
	testConsumerGroup = "trip-service"
)

func consumerFixture(t *testing.T) (*Consumer, *MockconsumerClient, *MockcommandHandler, *MocklagReader, *MocklagMetrics) {
	t.Helper()
	ctrl := gomock.NewController(t)
	cl, handler, admin, metrics := NewMockconsumerClient(ctrl), NewMockcommandHandler(ctrl), NewMocklagReader(ctrl), NewMocklagMetrics(ctrl)
	cl.EXPECT().PauseFetchPartitions(gomock.Any()).AnyTimes()
	cl.EXPECT().ResumeFetchPartitions(gomock.Any()).AnyTimes()
	c := &Consumer{
		config: ConsumerConfig{
			Brokers: []string{testBrokerAddress}, Topic: testCommandsTopic, Group: testConsumerGroup, Workers: 2, BatchSize: 100,
			RequestTimeout: time.Second, LagInterval: time.Hour,
		}, client: cl, handler: handler, admin: admin, metrics: metrics,
		logger: slog.New(slog.DiscardHandler), clientCancel: func() {}, done: make(chan struct{}),
	}
	return c, cl, handler, admin, metrics
}

func batch(partitions ...[]*kgo.Record) kgo.Fetches {
	parts := make([]kgo.FetchPartition, len(partitions))
	for i, records := range partitions {
		parts[i] = kgo.FetchPartition{Partition: int32(i), Records: records}
	}
	return kgo.Fetches{{Topics: []kgo.FetchTopic{{Topic: testCommandsTopic, Partitions: parts}}}}
}

func input(partition int32, offset int64) *kgo.Record {
	return &kgo.Record{Topic: testCommandsTopic, Partition: partition, Offset: offset, LeaderEpoch: 1}
}

func TestPartitionOrderIndependentProgressAndWorkerLimit(t *testing.T) {
	t.Parallel()
	c, cl, handler, _, _ := consumerFixture(t)
	entered, release, otherDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	var mu sync.Mutex
	next := make(map[int32]int64)
	active, maximum := 0, 0
	handler.EXPECT().Handle(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, record Record) error {
		mu.Lock()
		if record.Offset != next[record.Partition] {
			t.Errorf("partition %d: offset %d before %d", record.Partition, record.Offset, next[record.Partition])
		}
		next[record.Partition]++
		active++
		maximum = max(maximum, active)
		mu.Unlock()
		defer func() { mu.Lock(); active--; mu.Unlock() }()
		if record.Partition == 0 && record.Offset == 0 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		if record.Partition == 1 && record.Offset == 0 {
			awaitSignal(t, entered)
		}
		return nil
	}).Times(6)
	cl.EXPECT().CommitRecords(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, records ...*kgo.Record) error {
		mu.Lock()
		defer mu.Unlock()
		r := records[0]
		if next[r.Partition] != r.Offset+1 {
			t.Error("offset committed before processing")
		}
		if r.Partition == 1 && r.Offset == 1 {
			close(otherDone)
		}
		return nil
	}).Times(6)
	done := make(chan struct{})
	go func() {
		defer close(done)
		pool := newPartitionPool(c)
		defer pool.drain()
		pool.dispatch(t.Context(), t.Context(), batch([]*kgo.Record{input(0, 0), input(0, 1)}, []*kgo.Record{input(1, 0), input(1, 1)}, []*kgo.Record{input(2, 0), input(2, 1)}))
	}()
	awaitSignal(t, otherDone)
	releaseOnce.Do(func() { close(release) })
	awaitSignal(t, done)
	if maximum != c.config.Workers {
		t.Errorf("maximum workers = %d, want %d", maximum, c.config.Workers)
	}
}

func TestFailedDeliveryOrCommitDoesNotSkipMessages(t *testing.T) {
	t.Parallel()
	for _, failCommit := range []bool{false, true} {
		t.Run(map[bool]string{false: "delivery", true: "commit"}[failCommit], func(t *testing.T) {
			t.Parallel()
			c, cl, handler, _, _ := consumerFixture(t)
			failure := errors.New("broker unavailable")
			handlerErr := failure
			if failCommit {
				handlerErr = nil
				cl.EXPECT().CommitRecords(gomock.Any(), input(0, 10)).Return(failure)
			}
			handler.EXPECT().Handle(gomock.Any(), gomock.Cond(func(r Record) bool { return r.Partition == 0 && r.Offset == 10 })).Return(handlerErr)
			handler.EXPECT().Handle(gomock.Any(), gomock.Cond(func(r Record) bool { return r.Partition == 1 && r.Offset == 20 })).Return(nil)
			cl.EXPECT().CommitRecords(gomock.Any(), input(1, 20)).Return(nil)
			cl.EXPECT().SetOffsets(map[string]map[int32]kgo.EpochOffset{testCommandsTopic: {0: {Epoch: 1, Offset: 10}}})
			pool := newPartitionPool(c)
			defer pool.drain()
			pool.dispatch(t.Context(), t.Context(), batch([]*kgo.Record{input(0, 10), input(0, 11)}, []*kgo.Record{input(1, 20)}))
		})
	}
}

func TestConsumerShutdownDrainsCurrentRecord(t *testing.T) {
	t.Parallel()
	c, cl, handler, admin, metrics := consumerFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	c.config.Workers = 1
	var pollDone <-chan struct{}
	cl.EXPECT().PollRecords(gomock.Any(), c.config.BatchSize).DoAndReturn(func(ctx context.Context, _ int) kgo.Fetches {
		pollDone = ctx.Done()
		return batch([]*kgo.Record{input(0, 0), input(0, 1)})
	})
	handler.EXPECT().Handle(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _ Record) error {
		close(entered)
		select {
		case <-release:
			return ctx.Err()
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	cl.EXPECT().CommitRecords(gomock.Any(), input(0, 0)).Return(nil)
	cl.EXPECT().AllowRebalance().AnyTimes()
	cl.EXPECT().LeaveGroupContext(gomock.Any()).Return(nil)
	cl.EXPECT().Close()
	admin.EXPECT().Lag(gomock.Any(), c.config.Group).Return(kadm.DescribedGroupLags{c.config.Group: {}}, nil).AnyTimes()
	metrics.EXPECT().ConsumerLag(gomock.Any(), int64(0)).AnyTimes()
	if err := c.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := c.Start(t.Context()); !errors.Is(err, ErrConsumerStarted) {
		t.Fatalf("second start: %v", err)
	}
	awaitSignal(t, entered)
	stopped := make(chan error, 1)
	go func() { stopped <- c.Shutdown(t.Context()) }()
	awaitSignal(t, pollDone)
	select {
	case err := <-stopped:
		t.Fatalf("shutdown did not wait: %v", err)
	default:
	}
	releaseOnce.Do(func() { close(release) })
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	c.Close()
	if err := c.Start(t.Context()); !errors.Is(err, ErrConsumerStopped) {
		t.Fatalf("restart: %v", err)
	}
}

func TestConsumerShutdownDeadlineCancelsWork(t *testing.T) {
	t.Parallel()
	c, cl, handler, admin, metrics := consumerFixture(t)
	entered := make(chan struct{})
	c.config.Workers = 1
	cl.EXPECT().PollRecords(gomock.Any(), c.config.BatchSize).Return(batch([]*kgo.Record{input(0, 0)}))
	handler.EXPECT().Handle(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _ Record) error { close(entered); <-ctx.Done(); return ctx.Err() })
	cl.EXPECT().SetOffsets(gomock.Any())
	cl.EXPECT().AllowRebalance().AnyTimes()
	cl.EXPECT().LeaveGroupContext(gomock.Any()).Return(nil)
	cl.EXPECT().Close()
	admin.EXPECT().Lag(gomock.Any(), c.config.Group).Return(kadm.DescribedGroupLags{c.config.Group: {}}, nil).AnyTimes()
	metrics.EXPECT().ConsumerLag(gomock.Any(), int64(0)).AnyTimes()
	if err := c.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	awaitSignal(t, entered)
	ctx, cancel := context.WithDeadline(t.Context(), time.Unix(1, 0))
	defer cancel()
	if err := c.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shutdown: %v", err)
	}
	c.Close()
}

func TestConsumerCloseBeforeStart(t *testing.T) {
	t.Parallel()
	c, cl, _, _, _ := consumerFixture(t)
	cl.EXPECT().Close()
	c.Close()
	c.Close()
	ctx, cancel := context.WithDeadline(t.Context(), time.Unix(1, 0))
	defer cancel()
	if err := c.Shutdown(ctx); err != nil {
		t.Fatalf("already closed consumer: %v", err)
	}
	if err := c.Start(t.Context()); !errors.Is(err, ErrConsumerStopped) {
		t.Fatal(err)
	}
}

func TestConsumerLagErrorsDoNotProduceFalseMeasurements(t *testing.T) {
	t.Parallel()
	failure := errors.New("broker unavailable")
	for _, tc := range []struct {
		name   string
		groups kadm.DescribedGroupLags
		err    error
	}{
		{name: "network error", err: failure},
		{name: "missing group"},
		{name: "describe error", groups: kadm.DescribedGroupLags{testConsumerGroup: {DescribeErr: failure}}},
		{name: "offset error", groups: kadm.DescribedGroupLags{testConsumerGroup: {FetchErr: failure}}},
		{name: "partition error", groups: kadm.DescribedGroupLags{testConsumerGroup: {Lag: kadm.GroupLag{testCommandsTopic: {0: {Err: failure}}}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, _, _, admin, _ := consumerFixture(t)
			admin.EXPECT().Lag(gomock.Any(), c.config.Group).Return(tc.groups, tc.err)
			if err := c.measureLag(t.Context()); err == nil {
				t.Error("lag error ignored")
			}
		})
	}
}

func TestConsumerConstructionAndCancelledStart(t *testing.T) {
	t.Parallel()
	c, cl, handler, _, metrics := consumerFixture(t)
	if _, err := NewConsumer(t.Context(), ConsumerConfig{}, handler, metrics, c.logger); err == nil {
		t.Error("invalid consumer settings accepted")
	}
	real, err := NewConsumer(t.Context(), c.config, handler, metrics, c.logger)
	if err != nil {
		t.Fatal(err)
	}
	real.Close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.Start(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled start: %v", err)
	}
	cl.EXPECT().Close()
	c.Close()
}

func TestConsumerLagUsesCommittedGroupOffsets(t *testing.T) {
	t.Parallel()
	c, _, _, admin, metrics := consumerFixture(t)
	admin.EXPECT().Lag(gomock.Any(), c.config.Group).Return(kadm.DescribedGroupLags{c.config.Group: {Lag: kadm.GroupLag{testCommandsTopic: {0: {Lag: 10}, 1: {Lag: 20}}, "other": {0: {Lag: 100}}}}}, nil)
	metrics.EXPECT().ConsumerLag(gomock.Any(), int64(30))
	if err := c.measureLag(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func awaitSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for consumer event")
	}
}
