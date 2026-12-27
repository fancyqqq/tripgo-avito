package positions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"

	"github.com/fancyqqq/tripgo-avito/internal/model"
)

var (
	ErrStopped        = errors.New("position worker pool stopped")
	ErrAlreadyStarted = errors.New("position worker pool already started")
)

type EnqueueResult string

const (
	Queued    EnqueueResult = "queued"
	Duplicate EnqueueResult = "duplicate"
	Dropped   EnqueueResult = "dropped"
	Replaced  EnqueueResult = "replaced" // Accepted, evicting the newest waiting task.
)

type PoolConfig struct {
	Workers        int
	QueueSize      int
	RequestTimeout time.Duration
}

type Snapshot struct {
	QueueSize     int
	ActiveWorkers int
	Pending       int
}

type task struct {
	trip     model.StaleTrip
	origin   trace.SpanContext
	index    [2]int // Both indices are -1 once a worker has taken the task.
	sequence uint64
}

type Pool struct {
	config   PoolConfig
	gateway  pushGateway
	metrics  requestMetrics
	tracer   trace.Tracer
	logger   *slog.Logger
	queue    priorityQueue
	ready    *sync.Cond
	stopping chan struct{}
	pending  map[uuid.UUID]*task
	mu       sync.Mutex
	active   int
	started  bool
	closed   bool
	ctx      context.Context
	cancel   context.CancelFunc
	wg       sync.WaitGroup
	done     chan struct{}
}

func NewPool(cfg PoolConfig, gateway pushGateway, metrics requestMetrics, tracer trace.Tracer, logger *slog.Logger) (*Pool, error) {
	if cfg.Workers <= 0 || cfg.QueueSize <= 0 || cfg.RequestTimeout <= 0 {
		return nil, fmt.Errorf("position pool workers, queue size and request timeout must be positive")
	}
	if gateway == nil || metrics == nil || tracer == nil || logger == nil {
		return nil, fmt.Errorf("position pool dependencies must not be nil")
	}
	pool := &Pool{
		config: cfg, gateway: gateway, metrics: metrics, tracer: tracer, logger: logger,
		queue: newPriorityQueue(), pending: make(map[uuid.UUID]*task),
		stopping: make(chan struct{}), done: make(chan struct{}),
	}
	pool.ready = sync.NewCond(&pool.mu)
	return pool, nil
}

func (p *Pool) Enqueue(ctx context.Context, trip model.StaleTrip) (EnqueueResult, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	result, dropped, err := p.enqueue(ctx, trip)
	if result == Dropped || result == Replaced {
		p.logger.WarnContext(ctx, "position request queue full", "trip_id", dropped, "queue_size", p.config.QueueSize)
		p.metrics.RequestDropped(ctx)
	}
	return result, err
}

func (p *Pool) enqueue(ctx context.Context, trip model.StaleTrip) (EnqueueResult, uuid.UUID, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || (p.ctx != nil && p.ctx.Err() != nil) {
		return "", uuid.Nil, ErrStopped
	}
	if _, exists := p.pending[trip.TripID]; exists {
		return Duplicate, uuid.Nil, nil
	}
	result, dropped := Queued, uuid.Nil
	if p.queue.len() == p.config.QueueSize {
		latest := p.queue.newest()
		if !trip.LastActivityAt.Before(latest.trip.LastActivityAt) {
			return Dropped, trip.TripID, nil
		}
		p.queue.remove(latest)
		delete(p.pending, latest.trip.TripID)
		result, dropped = Replaced, latest.trip.TripID
	}
	queued := &task{trip: trip, origin: trace.SpanContextFromContext(ctx)}
	p.queue.push(queued)
	p.pending[trip.TripID] = queued
	p.ready.Signal()
	return result, dropped, nil
}

func (p *Pool) Cancel(id uuid.UUID) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if queued, exists := p.pending[id]; exists && queued.index[oldest] >= 0 {
		p.queue.remove(queued)
		delete(p.pending, id)
	}
}

func (p *Pool) Snapshot() Snapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	return Snapshot{QueueSize: p.queue.len(), ActiveWorkers: p.active, Pending: len(p.pending)}
}

func (p *Pool) Done() <-chan struct{} {
	return p.done
}
