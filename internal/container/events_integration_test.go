//go:build integration

package container

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/fancyqqq/tripgo-avito/internal/config"
	"github.com/fancyqqq/tripgo-avito/internal/gateway/events"
	"github.com/fancyqqq/tripgo-avito/internal/generated"
	tripv1 "github.com/fancyqqq/tripgo-avito/internal/generated/trip/v1"
)

type eventApp struct {
	ctx    context.Context
	app    *Container
	http   *httptest.Server
	client tripv1.TripServiceClient
}

func newEventApp(t *testing.T, cfg config.Config) *eventApp {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	app, err := New(ctx, cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	httpServer := httptest.NewUnstartedServer(app.HTTPServer.Handler)
	httpServer.Config.WriteTimeout = app.HTTPServer.WriteTimeout
	httpServer.Start()
	t.Cleanup(httpServer.Close)
	listener := bufconn.Listen(1 << 20)
	done := make(chan error, 1)
	go func() { done <- app.GRPCServer.Serve(listener) }()
	t.Cleanup(func() {
		app.GRPCServer.Close()
		if err := <-done; err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			t.Errorf("grpc serve: %v", err)
		}
	})
	conn, err := grpc.NewClient("passthrough:///test", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return &eventApp{ctx: ctx, app: app, http: httpServer, client: tripv1.NewTripServiceClient(conn)}
}

func (a *eventApp) request(t *testing.T, method, path string, body any) generated.Trip {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequestWithContext(a.ctx, method, a.http.URL+path, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := a.http.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	wantStatus := http.StatusOK
	if method == http.MethodPost && path == "/api/v1/trips" {
		wantStatus = http.StatusCreated
	}
	if response.StatusCode != wantStatus {
		body, _ := io.ReadAll(response.Body)
		t.Fatalf("%s %s returned %d: %s", method, path, response.StatusCode, body)
	}
	var result generated.Trip
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	return result
}

func (a *eventApp) createTrip(t *testing.T) generated.Trip {
	t.Helper()
	created := a.request(t, http.MethodPost, "/api/v1/trips", generated.CreateTripJSONRequestBody{
		UserId: uuid.New(), DriverId: uuid.New(), Price: 1450,
		StartPoint: generated.Coordinates{Latitude: 59.9398, Longitude: 30.3146},
		EndPoint:   generated.Coordinates{Latitude: 59.929, Longitude: 30.3626},
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), 5*time.Second)
		defer cancel()
		if _, err := a.app.pool.Exec(ctx, "DELETE FROM trips WHERE id = $1", created.Id); err != nil {
			t.Errorf("cleanup trip: %v", err)
		}
	})
	return created
}

func (a *eventApp) finishTrip(t *testing.T, transport string, created generated.Trip) generated.Trip {
	t.Helper()
	if transport == config.PushTransportHTTP {
		return a.request(t, http.MethodPost, "/api/v1/trips/"+created.Id.String()+"/finish", nil)
	}
	result, err := a.client.FinishTrip(a.ctx, &tripv1.FinishTripRequest{TripId: created.Id.String()})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != tripv1.TripStatus_TRIP_STATUS_COMPLETED || result.FinishedAt == nil {
		t.Fatalf("grpc finish result: %v", result)
	}
	finished := result.FinishedAt.AsTime()
	created.Status, created.FinishedAt = generated.Completed, &finished
	return created
}

func TestCompletedEventsReachRealBrokerFromBothTransports(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	app := newEventApp(t, cfg)
	reader, err := kgo.NewClient(kgo.SeedBrokers(cfg.Broker.Brokers...), kgo.ConsumeTopics(cfg.Broker.EventsTopic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reader.Close)
	expected := make(map[uuid.UUID]generated.Trip)
	for _, transport := range []string{config.PushTransportHTTP, config.PushTransportGRPC} {
		created := app.createTrip(t)
		completed := app.finishTrip(t, transport, created)
		expected[completed.Id] = completed
	}
	for len(expected) > 0 {
		fetches := reader.PollFetches(app.ctx)
		if errs := fetches.Errors(); len(errs) != 0 {
			t.Fatalf("consume events: %v", errs)
		}
		fetches.EachRecord(func(record *kgo.Record) {
			id, err := uuid.Parse(string(record.Key))
			if err != nil {
				return
			}
			completed, ok := expected[id]
			if !ok {
				return
			}
			assertCompletedEvent(t, record, completed)
			delete(expected, id)
		})
	}
}

func assertCompletedEvent(t *testing.T, record *kgo.Record, completed generated.Trip) {
	t.Helper()
	var event events.TripCompletedEvent
	if err := json.Unmarshal(record.Value, &event); err != nil {
		t.Fatal(err)
	}
	if event.EventID == uuid.Nil || event.EventType != events.TripCompletedType || event.TripID != completed.Id ||
		event.UserID != completed.UserId || event.DriverID != completed.DriverId || event.Price != completed.Price ||
		!event.StartedAt.Equal(completed.StartedAt) || !event.FinishedAt.Equal(*completed.FinishedAt) || event.OccurredAt.IsZero() {
		t.Fatalf("event fields changed: %+v", event)
	}
	headers := make(map[string]string)
	for _, header := range record.Headers {
		headers[header.Key] = string(header.Value)
	}
	if headers["event_type"] != events.TripCompletedType || headers["event_id"] != event.EventID.String() || headers["content-type"] != "application/json" {
		t.Errorf("unexpected headers: %v", headers)
	}
}

func TestUnavailableBrokerPreservesCompletedTripForBothTransports(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	cfg.Broker.Brokers, cfg.Broker.RequestTimeout = []string{listener.Addr().String()}, time.Second
	cfg.HTTP.WriteTimeout = 700 * time.Millisecond
	app := newEventApp(t, cfg)
	for _, transport := range []string{config.PushTransportHTTP, config.PushTransportGRPC} {
		created := app.createTrip(t)
		completed := app.finishTrip(t, transport, created)
		stored := app.request(t, http.MethodGet, "/api/v1/trips/"+created.Id.String(), nil)
		if stored.Status != generated.Completed || stored.FinishedAt == nil || !stored.FinishedAt.Equal(*completed.FinishedAt) {
			t.Errorf("trip did not remain completed: %+v", stored)
		}
	}
}
