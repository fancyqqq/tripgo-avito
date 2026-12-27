package config

import (
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var topicNamePattern = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

type BrokerConfig struct {
	Brokers        []string          `env:"BROKER_BROKERS,required,notEmpty"`
	DialAddressMap map[string]string `env:"BROKER_DIAL_ADDRESS_MAP" envKeyValSeparator:"="`
	EventsTopic    string            `env:"TRIP_EVENTS_TOPIC" envDefault:"trip.events.v1"`
	CommandsTopic  string            `env:"TRIP_COMMANDS_TOPIC" envDefault:"trip.commands.v1"`
	DLQTopic       string            `env:"TRIP_COMMANDS_DLQ_TOPIC" envDefault:"trip.commands.v1.dlq"`
	ConsumerGroup  string            `env:"CONSUMER_GROUP" envDefault:"trip-service"`
	Workers        int               `env:"CONSUMER_WORKERS" envDefault:"4"`
	BatchSize      int               `env:"CONSUMER_BATCH_SIZE" envDefault:"100"`
	LagInterval    time.Duration     `env:"CONSUMER_LAG_INTERVAL" envDefault:"15s"`
	CommandTimeout time.Duration     `env:"COMMAND_REQUEST_TIMEOUT" envDefault:"10s"`
	RequestTimeout time.Duration     `env:"BROKER_REQUEST_TIMEOUT" envDefault:"3s"`
}

func (c BrokerConfig) validate() error {
	if c.RequestTimeout < time.Second {
		return fmt.Errorf("BROKER_REQUEST_TIMEOUT must be at least 1s")
	}
	for _, broker := range c.Brokers {
		if !validBrokerAddress(broker) {
			return fmt.Errorf("BROKER_BROKERS entries must be host:port addresses with ports between 1 and 65535")
		}
	}
	for from, to := range c.DialAddressMap {
		if !validBrokerAddress(from) || !validBrokerAddress(to) {
			return fmt.Errorf("BROKER_DIAL_ADDRESS_MAP entries must map host:port to host:port")
		}
	}
	if len(c.Brokers) == 0 {
		return fmt.Errorf("BROKER_BROKERS must not be empty")
	}
	for name, topic := range map[string]string{"TRIP_EVENTS_TOPIC": c.EventsTopic, "TRIP_COMMANDS_TOPIC": c.CommandsTopic, "TRIP_COMMANDS_DLQ_TOPIC": c.DLQTopic} {
		if topic == "" || len(topic) > 249 || topic == "." || topic == ".." || !topicNamePattern.MatchString(topic) {
			return fmt.Errorf("%s must be a valid topic name", name)
		}
	}
	if c.EventsTopic == c.CommandsTopic || c.EventsTopic == c.DLQTopic || c.CommandsTopic == c.DLQTopic {
		return fmt.Errorf("TRIP_EVENTS_TOPIC, TRIP_COMMANDS_TOPIC and TRIP_COMMANDS_DLQ_TOPIC must be different")
	}
	if strings.TrimSpace(c.ConsumerGroup) == "" {
		return fmt.Errorf("CONSUMER_GROUP must not be empty")
	}
	if c.Workers <= 0 || c.BatchSize <= 0 {
		return fmt.Errorf("CONSUMER_WORKERS and CONSUMER_BATCH_SIZE must be greater than zero")
	}
	if c.LagInterval <= 0 || c.CommandTimeout <= 0 {
		return fmt.Errorf("CONSUMER_LAG_INTERVAL and COMMAND_REQUEST_TIMEOUT must be greater than zero")
	}
	return nil
}

func validBrokerAddress(address string) bool {
	host, port, err := net.SplitHostPort(address)
	if err != nil || strings.TrimSpace(host) == "" {
		return false
	}
	number, err := strconv.Atoi(port)
	return err == nil && number > 0 && number <= 65535
}
