package tripcommands

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/fancyqqq/tripgo-avito/internal/infra/kafka"
)

type Handler struct {
	useCase    useCase
	producer   producer
	dlqTopic   string
	metrics    metrics
	logger     *slog.Logger
	tracer     trace.Tracer
	propagator propagation.TextMapPropagator
	timeout    time.Duration
	now        func() time.Time
	mu         sync.Mutex
	pending    map[string]pendingDelivery
}

type pendingDelivery struct {
	offset  int64
	message kafka.Message
	cause   error
}

func New(useCase useCase, producer producer, dlqTopic string, metrics metrics, logger *slog.Logger,
	tracer trace.Tracer, propagator propagation.TextMapPropagator, timeout time.Duration, now func() time.Time,
) *Handler {
	return &Handler{
		useCase: useCase, producer: producer, dlqTopic: dlqTopic, metrics: metrics, logger: logger,
		tracer: tracer, propagator: propagator, timeout: timeout, now: now, pending: make(map[string]pendingDelivery),
	}
}

func (h *Handler) Handle(ctx context.Context, record kafka.Record) error {
	carrier := propagation.MapCarrier{}
	for _, header := range record.Headers {
		carrier[header.Key] = string(header.Value)
	}
	ctx = h.propagator.Extract(ctx, carrier)
	ctx, span := h.tracer.Start(ctx, "consume", trace.WithSpanKind(trace.SpanKindConsumer), trace.WithAttributes(
		attribute.String("messaging.system", "kafka"), attribute.String("messaging.destination.name", record.Topic),
		attribute.Int("messaging.destination.partition.id", int(record.Partition)),
	))
	defer span.End()
	if pending, ok := h.pendingFor(record); ok {
		span.RecordError(pending.cause)
		span.SetStatus(codes.Error, "command processing failed")
		return h.deliver(ctx, record, pending)
	}
	command, err := parse(record.Value, record.Key)
	reason := "invalid_command"
	duplicate := false
	if err == nil {
		commandCtx, cancel := context.WithTimeout(ctx, h.timeout)
		duplicate, err = h.useCase.Execute(commandCtx, command)
		cancel()
		reason = "processing_failed"
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "command processing failed")
		return h.deadLetter(ctx, record, reason, err)
	}
	result := "ok"
	if duplicate {
		result = "duplicate"
	}
	h.metrics.CommandConsumed(ctx, result)
	return nil
}

func (h *Handler) deadLetter(ctx context.Context, record kafka.Record, reason string, cause error) error {
	headers := make([]kafka.Header, len(record.Headers), len(record.Headers)+6)
	copy(headers, record.Headers)
	headers = append(headers,
		kafka.Header{Key: "dlq.reason", Value: []byte(reason)},
		kafka.Header{Key: "dlq.error", Value: []byte(cause.Error())},
		kafka.Header{Key: "dlq.original_topic", Value: []byte(record.Topic)},
		kafka.Header{Key: "dlq.original_partition", Value: []byte(strconv.FormatInt(int64(record.Partition), 10))},
		kafka.Header{Key: "dlq.original_offset", Value: []byte(strconv.FormatInt(record.Offset, 10))},
		kafka.Header{Key: "dlq.occurred_at", Value: []byte(h.now().UTC().Format(time.RFC3339Nano))},
	)
	h.logger.ErrorContext(ctx, "command routed to DLQ", "topic", record.Topic, "partition", record.Partition, "offset", record.Offset, "reason", reason, "error", cause)
	return h.deliver(ctx, record, pendingDelivery{
		offset: record.Offset, cause: cause,
		message: kafka.Message{Topic: h.dlqTopic, Key: record.Key, Value: record.Value, Headers: headers},
	})
}

func (h *Handler) deliver(ctx context.Context, record kafka.Record, pending pendingDelivery) error {
	key := record.Topic + "/" + strconv.FormatInt(int64(record.Partition), 10)
	start := time.Now()
	err := h.producer.Publish(ctx, pending.message)
	h.metrics.PublishDuration(ctx, pending.message.Topic, time.Since(start))
	if err != nil {
		h.mu.Lock()
		h.pending[key] = pending
		h.mu.Unlock()
		return fmt.Errorf("send command to DLQ: %w", err)
	}
	h.mu.Lock()
	delete(h.pending, key)
	h.mu.Unlock()
	h.metrics.CommandConsumed(ctx, "dlq")
	return nil
}

func (h *Handler) pendingFor(record kafka.Record) (pendingDelivery, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	key := record.Topic + "/" + strconv.FormatInt(int64(record.Partition), 10)
	pending, ok := h.pending[key]
	if ok && pending.offset == record.Offset {
		return pending, true
	}
	delete(h.pending, key)
	return pendingDelivery{}, false
}
