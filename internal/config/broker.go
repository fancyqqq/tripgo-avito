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
	Brokers        []string      `env:"BROKER_BROKERS,required,notEmpty"`
	EventsTopic    string        `env:"TRIP_EVENTS_TOPIC" envDefault:"trip.events.v1"`
	RequestTimeout time.Duration `env:"BROKER_REQUEST_TIMEOUT" envDefault:"3s"`
}

func (c BrokerConfig) validate() error {
	if c.RequestTimeout < time.Second {
		return fmt.Errorf("BROKER_REQUEST_TIMEOUT must be at least 1s")
	}
	for _, broker := range c.Brokers {
		host, port, err := net.SplitHostPort(broker)
		if err != nil || strings.TrimSpace(host) == "" {
			return fmt.Errorf("BROKER_BROKERS entries must be host:port addresses")
		}
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return fmt.Errorf("BROKER_BROKERS ports must be between 1 and 65535")
		}
	}
	if len(c.Brokers) == 0 {
		return fmt.Errorf("BROKER_BROKERS must not be empty")
	}
	if c.EventsTopic == "" || len(c.EventsTopic) > 249 || c.EventsTopic == "." || c.EventsTopic == ".." ||
		!topicNamePattern.MatchString(c.EventsTopic) {
		return fmt.Errorf("TRIP_EVENTS_TOPIC must be a valid topic name")
	}
	return nil
}
