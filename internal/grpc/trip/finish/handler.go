package finish

import (
	"context"

	"github.com/google/uuid"

	"github.com/fancyqqq/tripgo-avito/internal/domain/trip"
	tripv1 "github.com/fancyqqq/tripgo-avito/internal/generated/trip/v1"
	"github.com/fancyqqq/tripgo-avito/internal/grpc/trip/convert"
)

type useCase interface {
	Execute(context.Context, uuid.UUID) (trip.Trip, error)
}

type Handler struct {
	useCase useCase
}

func New(useCase useCase) *Handler {
	return &Handler{useCase: useCase}
}

func (h *Handler) Handle(ctx context.Context, request *tripv1.FinishTripRequest) (*tripv1.Trip, error) {
	id, err := convert.UUID(request.GetTripId(), "trip_id")
	if err != nil {
		return nil, err
	}
	result, err := h.useCase.Execute(ctx, id)
	if err != nil {
		return nil, err
	}
	return convert.Trip(result), nil
}
