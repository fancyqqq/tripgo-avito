package createcommand

import (
	"context"

	"github.com/google/uuid"

	"github.com/fancyqqq/tripgo-avito/internal/model"
)

type (
	createUseCase interface {
		Execute(context.Context, model.CreateTrip) (model.CreateTripResult, error)
	}
	inbox interface {
		Claim(context.Context, uuid.UUID, uuid.UUID) (bool, error)
	}
	txManager interface {
		Do(context.Context, func(context.Context) error) error
	}
)
