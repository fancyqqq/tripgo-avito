package grpc

import (
	"context"

	"github.com/google/uuid"

	"github.com/fancyqqq/tripgo-avito/internal/domain/trip"
	"github.com/fancyqqq/tripgo-avito/internal/model"
)

type (
	createUseCase interface {
		Execute(context.Context, model.CreateTrip) (model.CreateTripResult, error)
	}
	tripUseCase interface {
		Execute(context.Context, uuid.UUID) (trip.Trip, error)
	}
	positionUseCase interface {
		Execute(context.Context, model.CreatePosition) (trip.Position, error)
	}
	listUseCase interface {
		Execute(context.Context, uuid.UUID) ([]trip.Position, error)
	}
)
