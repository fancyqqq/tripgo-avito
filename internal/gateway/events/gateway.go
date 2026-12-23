package events

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/fancyqqq/tripgo-avito/internal/domain/trip"
	"github.com/fancyqqq/tripgo-avito/internal/infra/kafka"
)

const TripCompletedType = "trip.completed"

type TripCompletedEvent struct {
	EventID    uuid.UUID `json:"event_id"`
	EventType  string    `json:"event_type"`
	TripID     uuid.UUID `json:"trip_id"`
	UserID     uuid.UUID `json:"user_id"`
	DriverID   uuid.UUID `json:"driver_id"`
	Price      int64     `json:"price"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	OccurredAt time.Time `json:"occurred_at"`
}

type Gateway struct {
	producer   producer
	topic      string
	metrics    publishMetrics
	tracer     trace.Tracer
	propagator propagation.TextMapPropagator
	now        func() time.Time
}

func New(producer producer, topic string, metrics publishMetrics, tracer trace.Tracer, propagator propagation.TextMapPropagator, now func() time.Time) *Gateway {
	return &Gateway{producer: producer, topic: topic, metrics: metrics, tracer: tracer, propagator: propagator, now: now}
}

func (g *Gateway) PublishCompleted(ctx context.Context, completed trip.Trip) (publishErr error) {
	eventID := uuid.New()
	ctx, span := g.tracer.Start(ctx, "publish", trace.WithSpanKind(trace.SpanKindProducer), trace.WithAttributes(
		attribute.String("messaging.system", "kafka"), attribute.String("messaging.destination.name", g.topic),
		attribute.String("messaging.message.id", eventID.String()),
	))
	start := time.Now()
	defer func() {
		result := "ok"
		if publishErr != nil {
			result = "error"
			span.RecordError(publishErr)
			span.SetStatus(codes.Error, "event publication failed")
		}
		g.metrics.EventPublished(ctx, g.topic, TripCompletedType, result, time.Since(start))
		span.End()
	}()
	if completed.Status != trip.StatusCompleted || completed.FinishedAt == nil || completed.FinishedAt.IsZero() {
		return fmt.Errorf("cannot publish completed event without a completed trip and finish time")
	}
	body, err := json.Marshal(TripCompletedEvent{
		EventID: eventID, EventType: TripCompletedType, TripID: completed.ID, UserID: completed.UserID, DriverID: completed.DriverID,
		Price: completed.Price, StartedAt: completed.StartedAt.UTC(), FinishedAt: completed.FinishedAt.UTC(), OccurredAt: g.now().UTC(),
	})
	if err != nil {
		return fmt.Errorf("encode trip completed event: %w", err)
	}
	message := kafka.Message{
		Topic: g.topic, Key: []byte(completed.ID.String()), Value: body,
		Headers: []kafka.Header{
			{Key: "event_type", Value: []byte(TripCompletedType)},
			{Key: "event_id", Value: []byte(eventID.String())},
			{Key: "content-type", Value: []byte("application/json")},
		},
	}
	carrier := propagation.MapCarrier{}
	g.propagator.Inject(ctx, carrier)
	for key, value := range carrier {
		message.Headers = append(message.Headers, kafka.Header{Key: key, Value: []byte(value)})
	}
	if err := g.producer.Publish(ctx, message); err != nil {
		return fmt.Errorf("publish trip completed event: %w", err)
	}
	return nil
}
