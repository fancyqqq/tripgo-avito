package events

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/mock/gomock"

	"github.com/fancyqqq/tripgo-avito/internal/domain/trip"
	"github.com/fancyqqq/tripgo-avito/internal/infra/kafka"
)

func completedTrip() trip.Trip {
	at := time.Date(2026, 12, 8, 15, 0, 0, 123456000, time.FixedZone("local", 5*60*60))
	return trip.Trip{
		ID: uuid.New(), UserID: uuid.New(), DriverID: uuid.New(), Price: 1 << 40,
		StartedAt: at.Add(-time.Hour), FinishedAt: &at, Status: trip.StatusCompleted,
	}
}

func TestCompletedEventContractMetricsAndTrace(t *testing.T) {
	t.Parallel()
	for _, cause := range []error{nil, errors.New("broker unavailable")} {
		t.Run(map[bool]string{true: "error", false: "success"}[cause != nil], func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			producer, metrics := NewMockproducer(ctrl), NewMockpublishMetrics(ctrl)
			recorder := tracetest.NewSpanRecorder()
			provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			t.Cleanup(func() { _ = provider.Shutdown(t.Context()) })
			tracer := provider.Tracer("test")
			ctx, parent := tracer.Start(t.Context(), "finish")
			defer parent.End()
			completed := completedTrip()
			now := completed.FinishedAt.Add(time.Second)
			gateway := New(producer, "trip.events.v1", metrics, tracer, propagation.TraceContext{}, func() time.Time { return now })
			var previousID uuid.UUID
			for range 2 {
				producer.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, message kafka.Message) error {
					if message.Topic != "trip.events.v1" || string(message.Key) != completed.ID.String() {
						t.Errorf("unexpected destination: %+v", message)
					}
					event := assertEventBody(t, message.Value, completed, now)
					if event.EventID == previousID {
						t.Error("event ID was reused")
					}
					previousID = event.EventID
					headers := propagation.MapCarrier{}
					for _, header := range message.Headers {
						headers[header.Key] = string(header.Value)
					}
					if headers["event_type"] != TripCompletedType || headers["event_id"] != event.EventID.String() || headers["content-type"] != "application/json" {
						t.Errorf("unexpected headers: %+v", headers)
					}
					remote := trace.SpanContextFromContext(propagation.TraceContext{}.Extract(ctx, headers))
					publish := trace.SpanContextFromContext(ctx)
					if !remote.IsRemote() || remote.TraceID() != parent.SpanContext().TraceID() || remote.SpanID() != publish.SpanID() {
						t.Error("W3C trace context lost")
					}
					return cause
				})
				result := "ok"
				if cause != nil {
					result = "error"
				}
				metrics.EXPECT().EventPublished(gomock.Any(), "trip.events.v1", TripCompletedType, result, gomock.Any())
				if err := gateway.PublishCompleted(ctx, completed); !errors.Is(err, cause) {
					t.Errorf("publish error = %v, want %v", err, cause)
				}
			}
			spans := recorder.Ended()
			if len(spans) != 2 {
				t.Fatalf("publish spans = %d, want 2", len(spans))
			}
			for _, span := range spans {
				if span.Name() != "publish" || span.SpanKind() != trace.SpanKindProducer || span.Parent().SpanID() != parent.SpanContext().SpanID() {
					t.Errorf("unexpected publish span: %+v", span)
				}
			}
		})
	}
}

func TestInvalidEventIsCountedAsError(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"active", "missing finish time", "zero finish time", "invalid timestamp"} {
		t.Run(tc, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			producer, metrics := NewMockproducer(ctrl), NewMockpublishMetrics(ctrl)
			completed := completedTrip()
			switch tc {
			case "active":
				completed.Status = trip.StatusActive
			case "missing finish time":
				completed.FinishedAt = nil
			case "zero finish time":
				completed.FinishedAt = &time.Time{}
			case "invalid timestamp":
				completed.StartedAt = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
			}
			provider := sdktrace.NewTracerProvider()
			t.Cleanup(func() { _ = provider.Shutdown(t.Context()) })
			gateway := New(producer, "trip.events.v1", metrics, provider.Tracer("test"), propagation.TraceContext{}, time.Now)
			metrics.EXPECT().EventPublished(gomock.Any(), "trip.events.v1", TripCompletedType, "error", gomock.Any())
			if err := gateway.PublishCompleted(t.Context(), completed); err == nil {
				t.Error("invalid event accepted")
			}
		})
	}
}

func assertEventBody(t *testing.T, body []byte, completed trip.Trip, now time.Time) TripCompletedEvent {
	t.Helper()
	var event TripCompletedEvent
	if err := json.Unmarshal(body, &event); err != nil {
		t.Fatal(err)
	}
	if event.EventID == uuid.Nil || event.EventType != TripCompletedType ||
		event.TripID != completed.ID || event.UserID != completed.UserID || event.DriverID != completed.DriverID || event.Price != completed.Price ||
		!event.StartedAt.Equal(completed.StartedAt) || !event.FinishedAt.Equal(*completed.FinishedAt) || !event.OccurredAt.Equal(now) ||
		event.StartedAt.Location() != time.UTC || event.FinishedAt.Location() != time.UTC || event.OccurredAt.Location() != time.UTC {
		t.Errorf("event fields changed: %+v", event)
	}
	return event
}
