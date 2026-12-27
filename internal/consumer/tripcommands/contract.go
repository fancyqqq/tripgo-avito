package tripcommands

import (
	"context"
	"time"

	"github.com/fancyqqq/tripgo-avito/internal/infra/kafka"
	"github.com/fancyqqq/tripgo-avito/internal/model"
)

type (
	useCase interface {
		Execute(context.Context, model.CreateTripCommand) (bool, error)
	}
	producer interface {
		Publish(context.Context, kafka.Message) error
	}
	metrics interface {
		CommandConsumed(context.Context, string)
		PublishDuration(context.Context, string, time.Duration)
	}
)
