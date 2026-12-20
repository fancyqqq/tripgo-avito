//go:build integration

package container

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"

	"github.com/fancyqqq/tripgo-avito/internal/config"
)

func isolatedCommands(t *testing.T, cfg config.Config) (config.Config, *kgo.Client, *kadm.Client) {
	t.Helper()
	client, err := kgo.NewClient(kgo.SeedBrokers(cfg.Broker.Brokers...), kgo.RecordPartitioner(kgo.ManualPartitioner()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	admin := kadm.NewClient(client)
	suffix := uuid.NewString()
	cfg.Broker.CommandsTopic, cfg.Broker.DLQTopic, cfg.Broker.ConsumerGroup = "test.commands."+suffix, "test.dlq."+suffix, "test.group."+suffix
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	responses, err := admin.CreateTopics(ctx, 3, 1, nil, cfg.Broker.CommandsTopic, cfg.Broker.DLQTopic)
	if err != nil {
		t.Fatal(err)
	}
	if err := responses.Error(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 10*time.Second)
		defer cancel()
		if _, err := admin.DeleteGroups(ctx, cfg.Broker.ConsumerGroup); err != nil {
			t.Errorf("delete test group: %v", err)
		}
		if _, err := admin.DeleteTopics(ctx, cfg.Broker.CommandsTopic, cfg.Broker.DLQTopic); err != nil {
			t.Errorf("delete test topics: %v", err)
		}
	})
	return cfg, client, admin
}

func commandBody(t *testing.T, commandID, userID, driverID uuid.UUID, price int64) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"command_id": commandID, "user_id": userID, "driver_id": driverID, "price": price,
		"start_point": map[string]float64{"latitude": 60, "longitude": 30}, "end_point": map[string]float64{"latitude": 61, "longitude": 31},
		"issued_at": time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestCommandCreatesTripDuplicateIsIgnoredAndDLQDoesNotBlock(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg, writer, admin := isolatedCommands(t, cfg)
	app := newEventApp(t, cfg)
	if err := app.app.CommandConsumer.Start(app.ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(app.ctx), 5*time.Second)
		defer cancel()
		if err := app.app.CommandConsumer.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	}()
	user, driverA, driverB, driverC := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(app.ctx), 5*time.Second)
		defer cancel()
		if _, err := app.app.pool.Exec(ctx, "DELETE FROM trips WHERE driver_id IN ($1,$2,$3)", driverA, driverB, driverC); err != nil {
			t.Error(err)
		}
	})
	commandA, commandB, conflictID, invalidID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	valid := commandBody(t, commandA, user, driverA, 1450)
	conflict := commandBody(t, conflictID, user, driverA, 500)
	invalid := commandBody(t, invalidID, user, driverC, -1)
	goodAfterBad := commandBody(t, commandB, user, driverB, 600)
	records := []*kgo.Record{
		{Topic: cfg.Broker.CommandsTopic, Partition: 0, Key: []byte(driverA.String()), Value: valid},
		{Topic: cfg.Broker.CommandsTopic, Partition: 0, Key: []byte(driverA.String()), Value: valid},
		{Topic: cfg.Broker.CommandsTopic, Partition: 0, Key: []byte("broken"), Value: []byte("{bad-json")},
		{Topic: cfg.Broker.CommandsTopic, Partition: 0, Key: []byte(driverA.String()), Value: conflict},
		{Topic: cfg.Broker.CommandsTopic, Partition: 0, Key: []byte(driverC.String()), Value: invalid},
		{Topic: cfg.Broker.CommandsTopic, Partition: 0, Key: []byte(driverB.String()), Value: goodAfterBad},
		{Topic: cfg.Broker.CommandsTopic, Partition: 1, Key: []byte(driverA.String()), Value: valid},
	}
	for _, record := range records {
		record.Headers = []kgo.RecordHeader{{Key: "content-type", Value: []byte("application/json")}, {Key: "x-test", Value: []byte("preserved")}}
	}
	if err := writer.ProduceSync(app.ctx, records...).FirstErr(); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, app.ctx, func() bool {
		offsets, err := admin.FetchOffsets(app.ctx, cfg.Broker.ConsumerGroup)
		return err == nil && offsets[cfg.Broker.CommandsTopic][0].At >= records[5].Offset+1 && offsets[cfg.Broker.CommandsTopic][1].At >= records[6].Offset+1
	})
	var trips, inbox int
	if err := app.app.pool.QueryRow(app.ctx, "SELECT count(*) FROM trips WHERE driver_id IN ($1,$2,$3)", driverA, driverB, driverC).Scan(&trips); err != nil {
		t.Fatal(err)
	}
	if err := app.app.pool.QueryRow(app.ctx, "SELECT count(*) FROM processed_commands WHERE command_id IN ($1,$2,$3,$4)", commandA, commandB, conflictID, invalidID).Scan(&inbox); err != nil {
		t.Fatal(err)
	}
	if trips != 2 || inbox != 2 {
		t.Fatalf("trips=%d inbox=%d, want 2 each", trips, inbox)
	}
	var invalidClaim bool
	if err := app.app.pool.QueryRow(app.ctx, "SELECT EXISTS (SELECT 1 FROM processed_commands WHERE command_id=$1)", invalidID).Scan(&invalidClaim); err != nil {
		t.Fatal(err)
	}
	if invalidClaim {
		t.Fatal("failed command reservation was not rolled back")
	}
	assertRealDLQ(t, app.ctx, cfg, records[2:5])
	groups, err := admin.Lag(app.ctx, cfg.Broker.ConsumerGroup)
	if err != nil {
		t.Fatal(err)
	}
	group := groups[cfg.Broker.ConsumerGroup]
	if err := group.Error(); err != nil {
		t.Fatal(err)
	}
	if group.Lag.Total() != 0 {
		t.Errorf("group lag=%d, want zero", group.Lag.Total())
	}
}

func assertRealDLQ(t *testing.T, ctx context.Context, cfg config.Config, originals []*kgo.Record) {
	t.Helper()
	reader, err := kgo.NewClient(kgo.SeedBrokers(cfg.Broker.Brokers...), kgo.ConsumeTopics(cfg.Broker.DLQTopic), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	expected := make(map[string]*kgo.Record)
	for _, r := range originals {
		expected[string(r.Value)] = r
	}
	for len(expected) > 0 {
		fetches := reader.PollFetches(ctx)
		if errs := fetches.Errors(); len(errs) > 0 {
			t.Fatal(errs)
		}
		fetches.EachRecord(func(record *kgo.Record) {
			original, ok := expected[string(record.Value)]
			if !ok {
				t.Errorf("unexpected DLQ body: %s", record.Value)
				return
			}
			headers := make(map[string]string)
			for _, header := range record.Headers {
				headers[header.Key] = string(header.Value)
			}
			if string(record.Key) != string(original.Key) || headers["x-test"] != "preserved" || headers["content-type"] != "application/json" ||
				headers["dlq.original_topic"] != cfg.Broker.CommandsTopic || headers["dlq.original_partition"] != "0" ||
				headers["dlq.original_offset"] != fmt.Sprint(original.Offset) || headers["dlq.reason"] == "" || headers["dlq.error"] == "" {
				t.Errorf("invalid DLQ headers: %v", headers)
			}
			if _, err := time.Parse(time.RFC3339Nano, headers["dlq.occurred_at"]); err != nil {
				t.Error(err)
			}
			delete(expected, string(record.Value))
		})
	}
}

func waitForCondition(t *testing.T, ctx context.Context, condition func() bool) {
	t.Helper()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for !condition() {
		select {
		case <-ctx.Done():
			t.Fatalf("condition not reached: %v", ctx.Err())
		case <-ticker.C:
		}
	}
}

func TestNewCommandsProgressWhileAnotherPartitionWaitsForDatabase(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg, writer, admin := isolatedCommands(t, cfg)
	cfg.Broker.Workers, cfg.Broker.BatchSize = 2, 1
	cfg.Database.QueryTimeout, cfg.Broker.CommandTimeout = 12*time.Second, 15*time.Second
	app := newEventApp(t, cfg)
	user := uuid.New()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(app.ctx), 5*time.Second)
		defer cancel()
		if _, err := app.app.pool.Exec(ctx, "DELETE FROM trips WHERE user_id = $1", user); err != nil {
			t.Error(err)
		}
	})
	if err := app.app.CommandConsumer.Start(app.ctx); err != nil {
		t.Fatal(err)
	}
	defer app.app.CommandConsumer.Close()
	tx, err := app.app.pool.Begin(app.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(app.ctx)) }()
	blocked := uuid.New()
	if _, err := tx.Exec(app.ctx, "INSERT INTO processed_commands (command_id, trip_id) VALUES ($1,$2)", blocked, uuid.New()); err != nil {
		t.Fatal(err)
	}
	send := func(partition int32, id uuid.UUID) {
		t.Helper()
		driver := uuid.New()
		record := &kgo.Record{Topic: cfg.Broker.CommandsTopic, Partition: partition, Key: []byte(driver.String()), Value: commandBody(t, id, user, driver, 100)}
		if err := writer.ProduceSync(app.ctx, record).FirstErr(); err != nil {
			t.Fatal(err)
		}
	}
	send(0, blocked)
	waitForCondition(t, app.ctx, func() bool {
		var waiting bool
		err := tx.QueryRow(app.ctx, "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE pg_backend_pid() = ANY(pg_blocking_pids(pid)))").Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		return waiting
	})
	send(0, uuid.New())
	send(1, uuid.New())
	send(1, uuid.New())
	ctx, cancel := context.WithTimeout(app.ctx, 5*time.Second)
	defer cancel()
	waitForCondition(t, ctx, func() bool {
		offsets, err := admin.FetchOffsets(ctx, cfg.Broker.ConsumerGroup)
		return err == nil && offsets[cfg.Broker.CommandsTopic][1].At == 2
	})
	checkTrips := func(want int) {
		t.Helper()
		var count int
		if err := app.app.pool.QueryRow(app.ctx, "SELECT count(*) FROM trips WHERE user_id = $1", user).Scan(&count); err != nil || count != want {
			t.Fatalf("trips = %d, want %d: %v", count, want, err)
		}
	}
	checkTrips(2)
	if err := tx.Rollback(app.ctx); err != nil {
		t.Fatal(err)
	}
	waitForCondition(t, app.ctx, func() bool {
		offsets, err := admin.FetchOffsets(app.ctx, cfg.Broker.ConsumerGroup)
		return err == nil && offsets[cfg.Broker.CommandsTopic][0].At == 2
	})
	checkTrips(4)
}
