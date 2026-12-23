package config_test

import (
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fancyqqq/tripgo-avito/internal/config"
)

const (
	testBrokerAddress = "localhost:19092"
	commandsTopicEnv  = "TRIP_COMMANDS_TOPIC"
	invalidTopicName  = "bad topic"
	brokersEnv        = "BROKER_BROKERS"
	brokerTimeoutEnv  = "BROKER_REQUEST_TIMEOUT"
	eventsTopicEnv    = "TRIP_EVENTS_TOPIC"
)

func TestBrokerDefaultsAndOverrides(t *testing.T) {
	setTestEnvironment(t)
	for _, name := range []string{brokerTimeoutEnv, eventsTopicEnv} {
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load()
	if err != nil || cfg.Broker.EventsTopic != "trip.events.v1" || cfg.Broker.RequestTimeout != 3*time.Second || !reflect.DeepEqual(cfg.Broker.Brokers, []string{testBrokerAddress}) {
		t.Fatalf("default Broker = %+v, %v", cfg.Broker, err)
	}
	t.Setenv(brokersEnv, "broker1:9092,[::1]:9093")
	t.Setenv(eventsTopicEnv, "test.events.v1")
	t.Setenv(brokerTimeoutEnv, "1500ms")
	cfg, err = config.Load()
	if err != nil || cfg.Broker.EventsTopic != "test.events.v1" || cfg.Broker.RequestTimeout != 1500*time.Millisecond || !reflect.DeepEqual(cfg.Broker.Brokers, []string{"broker1:9092", "[::1]:9093"}) {
		t.Fatalf("configured Broker = %+v, %v", cfg.Broker, err)
	}
}

func TestBrokerInvalidSettings(t *testing.T) {
	for _, tc := range []struct {
		key, value string
	}{
		{key: brokersEnv},
		{key: brokersEnv, value: "localhost"},
		{key: brokersEnv, value: ":9092"},
		{key: brokersEnv, value: "localhost:0"},
		{key: brokersEnv, value: "localhost:65536"},
		{key: brokersEnv, value: "localhost:abc"},
		{key: brokerTimeoutEnv, value: "0s"},
		{key: brokerTimeoutEnv, value: "500ms"},
		{key: eventsTopicEnv, value: "."},
		{key: eventsTopicEnv, value: ".."},
		{key: eventsTopicEnv, value: invalidTopicName},
		{key: eventsTopicEnv, value: "bad!topic"},
		{key: eventsTopicEnv, value: strings.Repeat("t", 250)},
		{key: "CONSUMER_WORKERS", value: "0"},
		{key: "CONSUMER_BATCH_SIZE", value: "-1"},
		{key: "CONSUMER_LAG_INTERVAL", value: "0s"},
		{key: "COMMAND_REQUEST_TIMEOUT", value: "-1s"},
		{key: "CONSUMER_GROUP", value: " "},
		{key: commandsTopicEnv, value: invalidTopicName},
		{key: "TRIP_COMMANDS_DLQ_TOPIC", value: invalidTopicName},
		{key: commandsTopicEnv, value: "trip.events.v1"},
	} {
		t.Run(tc.key+"/"+tc.value, func(t *testing.T) {
			setTestEnvironment(t)
			t.Setenv(tc.key, tc.value)
			if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("Load = %v, want %s error", err, tc.key)
			}
		})
	}
}

func TestConsumerDefaultsAndOverrides(t *testing.T) {
	setTestEnvironment(t)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Broker.CommandsTopic != "trip.commands.v1" || cfg.Broker.DLQTopic != "trip.commands.v1.dlq" || cfg.Broker.ConsumerGroup != "trip-service" ||
		cfg.Broker.Workers != 4 || cfg.Broker.BatchSize != 100 || cfg.Broker.LagInterval != 15*time.Second || cfg.Broker.CommandTimeout != 10*time.Second {
		t.Fatalf("unexpected consumer defaults: %+v", cfg.Broker)
	}
	t.Setenv("CONSUMER_GROUP", "test-group")
	t.Setenv("CONSUMER_WORKERS", "2")
	t.Setenv("CONSUMER_BATCH_SIZE", "20")
	t.Setenv("CONSUMER_LAG_INTERVAL", "5s")
	t.Setenv("COMMAND_REQUEST_TIMEOUT", "7s")
	cfg, err = config.Load()
	if err != nil || cfg.Broker.ConsumerGroup != "test-group" || cfg.Broker.Workers != 2 || cfg.Broker.BatchSize != 20 || cfg.Broker.LagInterval != 5*time.Second || cfg.Broker.CommandTimeout != 7*time.Second {
		t.Fatalf("consumer overrides: %+v, %v", cfg.Broker, err)
	}
}

func TestBrokerDialAddressMap(t *testing.T) {
	setTestEnvironment(t)
	t.Setenv("BROKER_DIAL_ADDRESS_MAP", "localhost:19092=broker:9092,other:9092=[::1]:9093")
	cfg, err := config.Load()
	if err != nil || !reflect.DeepEqual(cfg.Broker.DialAddressMap, map[string]string{testBrokerAddress: "broker:9092", "other:9092": "[::1]:9093"}) {
		t.Fatalf("address map: %v, %v", cfg.Broker.DialAddressMap, err)
	}
	for _, value := range []string{"localhost=broker:9092", "localhost:9092=broken", "localhost:0=broker:9092"} {
		t.Setenv("BROKER_DIAL_ADDRESS_MAP", value)
		if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "BROKER_DIAL_ADDRESS_MAP") {
			t.Errorf("invalid map accepted: %s, %v", value, err)
		}
	}
}

func TestBrokerRequired(t *testing.T) {
	setTestEnvironment(t)
	if err := os.Unsetenv(brokersEnv); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), brokersEnv) {
		t.Fatalf("Load = %v, want missing brokers", err)
	}
}
