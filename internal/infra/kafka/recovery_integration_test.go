//go:build integration

package kafka

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel/metric/noop"
	"go.uber.org/mock/gomock"

	"github.com/fancyqqq/tripgo-avito/internal/infra/telemetry"
)

const afterReconnect = "after"

var errDisconnected = errors.New("test broker connection unavailable")

type brokerConnectionGate struct {
	mu      sync.Mutex
	blocked bool
	conns   map[*trackedConnection]struct{}
}

type trackedConnection struct {
	net.Conn
	gate *brokerConnectionGate
}

func (c *trackedConnection) Close() error {
	c.gate.mu.Lock()
	delete(c.gate.conns, c)
	c.gate.mu.Unlock()
	return c.Conn.Close()
}

func (g *brokerConnectionGate) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	g.mu.Lock()
	blocked := g.blocked
	g.mu.Unlock()
	if blocked {
		return nil, errDisconnected
	}
	dialer := net.Dialer{Timeout: time.Second}
	conn, err := dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.blocked {
		_ = conn.Close()
		return nil, errDisconnected
	}
	tracked := &trackedConnection{Conn: conn, gate: g}
	g.conns[tracked] = struct{}{}
	return tracked, nil
}

func (g *brokerConnectionGate) disconnect() {
	g.mu.Lock()
	g.blocked = true
	conns := make([]*trackedConnection, 0, len(g.conns))
	for conn := range g.conns {
		conns = append(conns, conn)
	}
	g.mu.Unlock()
	for _, conn := range conns {
		_ = conn.Close()
	}
}

func (g *brokerConnectionGate) reconnect() {
	g.mu.Lock()
	g.blocked = false
	g.mu.Unlock()
}

func TestConsumerReconnectsAfterBrokerConnectionLoss(t *testing.T) {
	brokers := os.Getenv("BROKER_BROKERS")
	if brokers == "" {
		t.Fatal("BROKER_BROKERS is not set, run via make test-integration")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	writer, err := kgo.NewClient(kgo.SeedBrokers(strings.Split(brokers, ",")...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(writer.Close)
	admin := kadm.NewClient(writer)
	suffix := uuid.NewString()
	topic, group := "test.recovery."+suffix, "test.recovery.group."+suffix
	created, err := admin.CreateTopics(ctx, 1, 1, nil, topic)
	if err != nil {
		t.Fatal(err)
	}
	if err := created.Error(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 5*time.Second)
		defer cancel()
		if _, err := admin.DeleteGroups(ctx, group); err != nil {
			t.Error(err)
		}
		if _, err := admin.DeleteTopics(ctx, topic); err != nil {
			t.Error(err)
		}
	})
	gate := &brokerConnectionGate{conns: make(map[*trackedConnection]struct{})}
	metrics, err := telemetry.NewCommandMetrics(noop.NewMeterProvider().Meter("recovery-test"))
	if err != nil {
		t.Fatal(err)
	}
	received := make(chan string, 2)
	handler := NewMockcommandHandler(gomock.NewController(t))
	handler.EXPECT().Handle(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, record Record) error {
		received <- string(record.Value)
		return nil
	}).Times(2)
	consumer, err := NewConsumer(ctx, ConsumerConfig{
		Brokers: strings.Split(brokers, ","), Topic: topic, Group: group,
		Workers: 2, BatchSize: 10, RequestTimeout: time.Second, LagInterval: time.Hour,
	}, handler, metrics, slog.New(slog.DiscardHandler), kgo.Dialer(gate.DialContext))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(consumer.Close)
	t.Cleanup(gate.reconnect)
	if err := consumer.Start(ctx); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"before", afterReconnect} {
		if value == afterReconnect {
			gate.disconnect()
		}
		record := &kgo.Record{Topic: topic, Value: []byte(value)}
		if err := writer.ProduceSync(ctx, record).FirstErr(); err != nil {
			t.Fatal(err)
		}
		if value == afterReconnect {
			select {
			case value := <-received:
				t.Fatalf("record consumed while disconnected: %s", value)
			default:
			}
			select {
			case <-consumer.done:
				t.Fatal("consumer exited after connection loss")
			default:
			}
			gate.reconnect()
		}
		select {
		case actual := <-received:
			if actual != value {
				t.Errorf("record = %s, want %s", actual, value)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		waitCommitted(t, ctx, admin, group, record)
	}
	if err := consumer.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

func waitCommitted(t *testing.T, ctx context.Context, admin *kadm.Client, group string, record *kgo.Record) {
	t.Helper()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		offsets, err := admin.FetchOffsets(ctx, group)
		if err == nil && offsets[record.Topic][record.Partition].At >= record.Offset+1 {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
}
