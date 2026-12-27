package tripcommands

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/mock/gomock"

	"github.com/fancyqqq/tripgo-avito/internal/domain/trip"
	"github.com/fancyqqq/tripgo-avito/internal/infra/kafka"
	"github.com/fancyqqq/tripgo-avito/internal/model"
)

const (
	commandsTopic = "trip.commands.v1"
	dlqTopic      = "trip.commands.v1.dlq"
)

func sampleCommand(t *testing.T) (kafka.Record, model.CreateTripCommand) {
	t.Helper()
	cmd := model.CreateTripCommand{CommandID: uuid.New(), Trip: model.CreateTrip{
		UserID: uuid.New(), DriverID: uuid.New(), Price: 1450,
		Start: trip.Point{Latitude: 60, Longitude: 30}, End: trip.Point{Latitude: 61, Longitude: 31},
	}}
	body, err := json.Marshal(map[string]any{
		"command_id": cmd.CommandID, "user_id": cmd.Trip.UserID, "driver_id": cmd.Trip.DriverID,
		"price": cmd.Trip.Price, "start_point": map[string]float64{"latitude": 60, "longitude": 30},
		"end_point": map[string]float64{"latitude": 61, "longitude": 31}, "issued_at": "2026-12-08T12:00:00Z",
	})
	if err != nil {
		t.Fatal(err)
	}
	return kafka.Record{Message: kafka.Message{
		Topic: commandsTopic, Key: []byte(cmd.Trip.DriverID.String()), Value: body,
		Headers: []kafka.Header{{Key: "content-type", Value: []byte("application/json")}},
	}, Partition: 2, Offset: 42}, cmd
}

func testHandler(t *testing.T) (*Handler, *MockuseCase, *Mockproducer, *Mockmetrics) {
	t.Helper()
	ctrl := gomock.NewController(t)
	uc, producer, metrics := NewMockuseCase(ctrl), NewMockproducer(ctrl), NewMockmetrics(ctrl)
	h := New(uc, producer, dlqTopic, metrics, slog.New(slog.DiscardHandler), noop.NewTracerProvider().Tracer("test"), propagation.TraceContext{}, time.Second,
		func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) })
	return h, uc, producer, metrics
}

func TestValidAndDuplicateCommand(t *testing.T) {
	t.Parallel()
	for _, duplicate := range []bool{false, true} {
		t.Run(map[bool]string{false: "ok", true: "duplicate"}[duplicate], func(t *testing.T) {
			t.Parallel()
			h, uc, _, metrics := testHandler(t)
			record, command := sampleCommand(t)
			uc.EXPECT().Execute(gomock.Any(), command).DoAndReturn(func(ctx context.Context, _ model.CreateTripCommand) (bool, error) {
				if _, ok := ctx.Deadline(); !ok {
					t.Error("command deadline missing")
				}
				return duplicate, nil
			})
			metrics.EXPECT().CommandConsumed(gomock.Any(), map[bool]string{false: "ok", true: "duplicate"}[duplicate])
			if err := h.Handle(t.Context(), record); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestInvalidCommandAndBusinessFailureGoToDLQ(t *testing.T) {
	t.Parallel()
	for _, invalid := range []bool{false, true} {
		t.Run(map[bool]string{false: "business failure", true: "invalid JSON"}[invalid], func(t *testing.T) {
			t.Parallel()
			h, uc, producer, metrics := testHandler(t)
			record, command := sampleCommand(t)
			if invalid {
				record.Value = []byte("{broken")
			} else {
				uc.EXPECT().Execute(gomock.Any(), command).Return(false, trip.ErrDriverBusy)
			}
			producer.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, msg kafka.Message) error {
				assertDLQ(t, record, msg)
				return nil
			})
			metrics.EXPECT().PublishDuration(gomock.Any(), dlqTopic, gomock.Any())
			metrics.EXPECT().CommandConsumed(gomock.Any(), "dlq")
			if err := h.Handle(t.Context(), record); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func assertDLQ(t *testing.T, record kafka.Record, message kafka.Message) {
	t.Helper()
	if message.Topic != dlqTopic || !reflect.DeepEqual(message.Key, record.Key) || !reflect.DeepEqual(message.Value, record.Value) {
		t.Errorf("original message changed: %+v", message)
	}
	if !reflect.DeepEqual(message.Headers[:len(record.Headers)], record.Headers) {
		t.Error("original headers changed")
	}
	headers := make(map[string]string)
	for _, header := range message.Headers {
		headers[header.Key] = string(header.Value)
	}
	for key, want := range map[string]string{"dlq.original_topic": commandsTopic, "dlq.original_partition": "2", "dlq.original_offset": "42", "dlq.occurred_at": "2026-12-08T12:00:00Z"} {
		if headers[key] != want {
			t.Errorf("header %s = %q, want %q", key, headers[key], want)
		}
	}
	if headers["dlq.reason"] == "" || headers["dlq.error"] == "" {
		t.Error("DLQ reason or error missing")
	}
}

func TestDLQFailureDoesNotRepeatBusinessOperation(t *testing.T) {
	t.Parallel()
	h, uc, producer, metrics := testHandler(t)
	record, command := sampleCommand(t)
	uc.EXPECT().Execute(gomock.Any(), command).Return(false, trip.ErrDriverBusy)
	h.dlqTopic = "custom.dlq"
	metrics.EXPECT().PublishDuration(gomock.Any(), h.dlqTopic, gomock.Any()).Times(2)
	failure := errors.New("DLQ unavailable")
	var first kafka.Message
	producer.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, message kafka.Message) error { first = message; return failure })
	if err := h.Handle(t.Context(), record); !errors.Is(err, failure) {
		t.Fatalf("DLQ error lost: %v", err)
	}
	producer.EXPECT().Publish(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, message kafka.Message) error {
		if !reflect.DeepEqual(first, message) {
			t.Error("pending DLQ message changed")
		}
		return nil
	})
	metrics.EXPECT().CommandConsumed(gomock.Any(), "dlq")
	if err := h.Handle(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	if len(h.pending) != 0 {
		t.Error("completed delivery retained")
	}
}

func TestCommandValidation(t *testing.T) {
	t.Parallel()
	record, _ := sampleCommand(t)
	var original map[string]any
	if err := json.Unmarshal(record.Value, &original); err != nil {
		t.Fatal(err)
	}
	for field := range original {
		body := make(map[string]any)
		for key, value := range original {
			body[key] = value
		}
		delete(body, field)
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parse(data, record.Key); err == nil {
			t.Errorf("missing %s accepted", field)
		}
		invalid := bytes.Replace(record.Value, []byte(field), bytes.ToUpper([]byte(field)), 1)
		if _, err := parse(invalid, record.Key); err == nil {
			t.Errorf("accepted command missing exact field %q", field)
		}
	}
	for _, body := range []string{"null", "[]", "{}", "invalid"} {
		if _, err := parse([]byte(body), record.Key); err == nil {
			t.Errorf("accepted %s", body)
		}
	}
	if _, err := parse(record.Value, []byte("wrong-key")); err == nil {
		t.Error("mismatched key accepted")
	}
	original["future_field"] = "ignored"
	data, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parse(data, record.Key); err != nil {
		t.Errorf("unknown field rejected: %v", err)
	}
}

func TestCommandFieldNamesAreCaseSensitive(t *testing.T) {
	t.Parallel()
	record, want := sampleCommand(t)
	body := bytes.Replace(record.Value, []byte(`"price":1450`), []byte(`"price":1450,"PRICE":1`), 1)
	body = bytes.Replace(body, []byte(`"latitude":60`), []byte(`"latitude":60,"LATITUDE":0`), 1)
	got, err := parse(body, record.Key)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("unknown fields changed command: %+v, %v", got, err)
	}
	invalid := bytes.Replace(record.Value, []byte(`"longitude"`), []byte(`"LONGITUDE"`), 1)
	if _, err := parse(invalid, record.Key); err == nil {
		t.Error("accepted a coordinate without longitude")
	}
}

func TestUppercasePriceAloneGoesToDLQ(t *testing.T) {
	t.Parallel()
	h, _, producer, metrics := testHandler(t)
	record, _ := sampleCommand(t)
	record.Value = bytes.Replace(record.Value, []byte(`"price"`), []byte(`"PRICE"`), 1)
	producer.EXPECT().Publish(gomock.Any(), gomock.Any()).Do(func(_ context.Context, message kafka.Message) {
		assertDLQ(t, record, message)
	})
	metrics.EXPECT().PublishDuration(gomock.Any(), dlqTopic, gomock.Any())
	metrics.EXPECT().CommandConsumed(gomock.Any(), "dlq")
	if err := h.Handle(t.Context(), record); err != nil {
		t.Fatal(err)
	}
}
