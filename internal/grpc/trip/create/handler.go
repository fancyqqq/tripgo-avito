package create

import (
	"context"

	tripv1 "github.com/fancyqqq/tripgo-avito/internal/generated/trip/v1"
	"github.com/fancyqqq/tripgo-avito/internal/grpc/trip/convert"
	"github.com/fancyqqq/tripgo-avito/internal/model"
)

type useCase interface {
	Execute(context.Context, model.CreateTrip) (model.CreateTripResult, error)
}

type Handler struct {
	useCase useCase
}

func New(useCase useCase) *Handler {
	return &Handler{useCase: useCase}
}

func (h *Handler) Handle(ctx context.Context, request *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	in, err := convert.CreateTrip(request)
	if err != nil {
		return nil, err
	}
	result, err := h.useCase.Execute(ctx, in)
	if err != nil {
		return nil, err
	}
	return convert.Trip(result.Trip), nil
}
