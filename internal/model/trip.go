package model

import (
	"github.com/google/uuid"

	"github.com/fancyqqq/tripgo-avito/internal/domain/trip"
)

type CreateTrip struct {
	ID             uuid.UUID
	IdempotencyKey *uuid.UUID
	UserID         uuid.UUID
	DriverID       uuid.UUID
	Start          trip.Point
	End            trip.Point
	Price          int64
}

type CreateTripCommand struct {
	CommandID uuid.UUID
	Trip      CreateTrip
}

type CreateTripResult struct {
	trip.Trip
	Replayed bool
}
