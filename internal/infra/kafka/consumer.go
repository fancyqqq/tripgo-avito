package kafka

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
)

var (
	ErrConsumerStopped = errors.New("consumer stopped")
	ErrConsumerStarted = errors.New("consumer already started")
)

type Record struct {
	Message
	Partition int32
	Offset    int64
}

type ConsumerConfig struct {
	Brokers        []string
	Topic          string
	Group          string
	Workers        int
	BatchSize      int
	RequestTimeout time.Duration
	LagInterval    time.Duration
}

type Consumer struct {
	config       ConsumerConfig
	client       consumerClient
	admin        lagReader
	handler      commandHandler
	metrics      lagMetrics
	logger       *slog.Logger
	mu           sync.Mutex
	started      bool
	closed       bool
	pollCancel   context.CancelFunc
	workCancel   context.CancelFunc
	clientCancel context.CancelFunc
	done         chan struct{}
}

func NewConsumer(ctx context.Context, cfg ConsumerConfig, handler commandHandler, metrics lagMetrics, logger *slog.Logger, options ...kgo.Opt) (*Consumer, error) {
	if len(cfg.Brokers) == 0 || cfg.Topic == "" || cfg.Group == "" || cfg.Workers <= 0 || cfg.BatchSize <= 0 || cfg.RequestTimeout <= 0 || cfg.LagInterval <= 0 {
		return nil, fmt.Errorf("invalid kafka consumer configuration")
	}
	clientCtx, clientCancel := context.WithCancel(context.WithoutCancel(ctx))
	options = append([]kgo.Opt{
		kgo.WithContext(clientCtx), kgo.SeedBrokers(cfg.Brokers...), kgo.ConsumerGroup(cfg.Group),
		kgo.ConsumeTopics(cfg.Topic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()), kgo.DisableAutoCommit(),
		kgo.BlockRebalanceOnPoll(), kgo.DialTimeout(cfg.RequestTimeout), kgo.RequestTimeoutOverhead(cfg.RequestTimeout),
	}, options...)
	cl, err := kgo.NewClient(options...)
	if err != nil {
		clientCancel()
		return nil, fmt.Errorf("init kafka consumer: %w", err)
	}
	return &Consumer{
		config: cfg, client: cl, admin: kadm.NewClient(cl), handler: handler, metrics: metrics,
		logger: logger, clientCancel: clientCancel, done: make(chan struct{}),
	}, nil
}

func (c *Consumer) Start(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrConsumerStopped
	}
	if c.started {
		return ErrConsumerStarted
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	workCtx, workCancel := context.WithCancel(ctx)
	pollCtx, pollCancel := context.WithCancel(workCtx)
	c.workCancel, c.pollCancel, c.started = workCancel, pollCancel, true
	go c.run(workCtx, pollCtx)
	return nil
}

func (c *Consumer) run(workCtx, pollCtx context.Context) {
	var sampler sync.WaitGroup
	sampler.Go(func() { c.sampleLag(pollCtx) })
	defer func() {
		c.pollCancel()
		sampler.Wait()
		c.client.AllowRebalance()
		ctx, cancel := context.WithTimeout(context.WithoutCancel(workCtx), c.config.RequestTimeout)
		if err := c.client.LeaveGroupContext(ctx); err != nil {
			c.logger.WarnContext(ctx, "consumer leave group failed", "error", err)
		}
		cancel()
		c.clientCancel()
		c.client.Close()
		c.workCancel()
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		close(c.done)
	}()
	for pollCtx.Err() == nil {
		fetches := c.client.PollRecords(pollCtx, c.config.BatchSize)
		if pollCtx.Err() == nil {
			for _, err := range fetches.Errors() {
				c.logger.WarnContext(workCtx, "consumer fetch failed", "error", err.Err)
			}
			c.processBatch(workCtx, pollCtx, fetches)
		}
		c.client.AllowRebalance()
	}
}

func (c *Consumer) Shutdown(ctx context.Context) error {
	c.stop(false)
	select {
	case <-c.done:
		return nil
	default:
	}
	select {
	case <-c.done:
		return nil
	case <-ctx.Done():
		c.stop(true)
		<-c.done
		return ctx.Err()
	}
}

func (c *Consumer) Close() {
	c.stop(true)
	<-c.done
}

func (c *Consumer) stop(force bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if !c.started {
		select {
		case <-c.done:
		default:
			c.clientCancel()
			c.client.Close()
			close(c.done)
		}
		return
	}
	c.pollCancel()
	if force {
		c.workCancel()
		c.clientCancel()
	}
}
