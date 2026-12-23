package addposition

import (
	"context"

	"github.com/fancyqqq/tripgo-avito/internal/domain/trip"
	tripv1 "github.com/fancyqqq/tripgo-avito/internal/generated/trip/v1"
	"github.com/fancyqqq/tripgo-avito/internal/grpc/trip/convert"
	"github.com/fancyqqq/tripgo-avito/internal/model"
)

type useCase interface {
	Execute(context.Context, model.CreatePosition) (trip.Position, error)
}

type Handler struct {
	useCase useCase
}

func New(useCase useCase) *Handler {
	return &Handler{useCase: useCase}
}

func (h *Handler) Handle(ctx context.Context, request *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	in, err := convert.CreatePosition(request)
	if err != nil {
		return nil, err
	}
	result, err := h.useCase.Execute(ctx, in)
	if err != nil {
		return nil, err
	}
	return convert.Position(result), nil
}
