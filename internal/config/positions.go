package config

import (
	"fmt"
	"time"
)

type PositionsConfig struct {
	CheckInterval time.Duration `env:"POSITION_CHECK_INTERVAL" envDefault:"30s"`
	StaleAfter    time.Duration `env:"POSITION_STALE_AFTER" envDefault:"60s"`
	ScanBatchSize int           `env:"POSITION_SCAN_BATCH_SIZE" envDefault:"100"`
	Workers       int           `env:"POSITION_WORKERS" envDefault:"4"`
	QueueSize     int           `env:"POSITION_QUEUE_SIZE" envDefault:"100"`
}

func (c PositionsConfig) validate() error {
	if c.CheckInterval <= 0 {
		return fmt.Errorf("POSITION_CHECK_INTERVAL must be greater than zero")
	}
	if c.StaleAfter <= 0 {
		return fmt.Errorf("POSITION_STALE_AFTER must be greater than zero")
	}
	if c.ScanBatchSize <= 0 {
		return fmt.Errorf("POSITION_SCAN_BATCH_SIZE must be greater than zero")
	}
	if c.Workers <= 0 {
		return fmt.Errorf("POSITION_WORKERS must be greater than zero")
	}
	if c.QueueSize <= 0 {
		return fmt.Errorf("POSITION_QUEUE_SIZE must be greater than zero")
	}

	return nil
}
