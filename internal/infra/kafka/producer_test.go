package kafka

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
)

const testBrokerAddress = "localhost:19092"

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func TestProducerMessageAndDeadline(t *testing.T) {
	t.Parallel()
	for _, cause := range []error{nil, errors.New("broker unavailable"), context.DeadlineExceeded} {
		t.Run(map[bool]string{true: "error", false: "success"}[cause != nil], func(t *testing.T) {
			t.Parallel()
			cl := NewMockclient(gomock.NewController(t))
			producer := &Producer{client: cl, timeout: time.Second}
			message := Message{Topic: "trip.events.v1", Key: []byte("trip-id"), Value: []byte(`{"event":"completed"}`), Headers: []Header{{Key: "content-type", Value: []byte("application/json")}}}
			var requestContext context.Context
			cl.EXPECT().ProduceSync(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, records ...*kgo.Record) kgo.ProduceResults {
				requestContext = ctx
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > producer.timeout {
					t.Errorf("unexpected deadline: %v", deadline)
				}
				want := &kgo.Record{Topic: message.Topic, Key: message.Key, Value: message.Value, Headers: []kgo.RecordHeader{{Key: message.Headers[0].Key, Value: message.Headers[0].Value}}}
				if len(records) != 1 || !reflect.DeepEqual(records[0], want) {
					t.Fatalf("record changed: %+v", records)
				}
				return kgo.ProduceResults{{Record: records[0], Err: cause}}
			})
			if err := producer.Publish(t.Context(), message); !errors.Is(err, cause) {
				t.Errorf("cause lost: %v, want %v", err, cause)
			}
			if !errors.Is(requestContext.Err(), context.Canceled) {
				t.Error("request context was not released")
			}
			cl.EXPECT().Close()
			producer.Close()
		})
	}
}

func TestNewProducer(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		brokers []string
		timeout time.Duration
	}{
		{timeout: time.Second},
		{brokers: []string{testBrokerAddress}},
		{brokers: []string{testBrokerAddress}, timeout: 500 * time.Millisecond},
	} {
		if producer, err := NewProducer(tc.brokers, tc.timeout); err == nil {
			producer.Close()
			t.Error("invalid producer settings accepted")
		}
	}
	producer, err := NewProducer([]string{testBrokerAddress}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	producer.Close()
}
