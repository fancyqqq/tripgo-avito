package events

import (
	"context"
	"time"

	"github.com/fancyqqq/tripgo-avito/internal/infra/kafka"
)

type (
	producer interface {
		Publish(context.Context, kafka.Message) error
	}
	publishMetrics interface {
		EventPublished(context.Context, string, string, string, time.Duration)
	}
)
