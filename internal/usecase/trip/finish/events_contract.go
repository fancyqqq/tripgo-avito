package finish

import (
	"context"

	"github.com/google/uuid"

	"github.com/fancyqqq/tripgo-avito/internal/domain/trip"
)

type (
	finishUseCase interface {
		Execute(context.Context, uuid.UUID) (trip.Trip, error)
	}
	completedPublisher interface {
		PublishCompleted(context.Context, trip.Trip) error
	}
)
