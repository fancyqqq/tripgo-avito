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
	brokersEnv       = "BROKER_BROKERS"
	brokerTimeoutEnv = "BROKER_REQUEST_TIMEOUT"
	eventsTopicEnv   = "TRIP_EVENTS_TOPIC"
)

func TestBrokerDefaultsAndOverrides(t *testing.T) {
	setTestEnvironment(t)
	for _, name := range []string{brokerTimeoutEnv, eventsTopicEnv} {
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load()
	if err != nil || cfg.Broker.EventsTopic != "trip.events.v1" || cfg.Broker.RequestTimeout != 3*time.Second || !reflect.DeepEqual(cfg.Broker.Brokers, []string{"localhost:19092"}) {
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
		{key: eventsTopicEnv, value: "bad topic"},
		{key: eventsTopicEnv, value: "bad!topic"},
		{key: eventsTopicEnv, value: strings.Repeat("t", 250)},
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

func TestBrokerRequired(t *testing.T) {
	setTestEnvironment(t)
	if err := os.Unsetenv(brokersEnv); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), brokersEnv) {
		t.Fatalf("Load = %v, want missing brokers", err)
	}
}
