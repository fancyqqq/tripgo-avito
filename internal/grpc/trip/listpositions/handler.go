package listpositions

import (
	"context"

	"github.com/google/uuid"

	"github.com/fancyqqq/tripgo-avito/internal/domain/trip"
	tripv1 "github.com/fancyqqq/tripgo-avito/internal/generated/trip/v1"
	"github.com/fancyqqq/tripgo-avito/internal/grpc/trip/convert"
)

type useCase interface {
	Execute(context.Context, uuid.UUID) ([]trip.Position, error)
}

type Handler struct {
	useCase useCase
}

func New(useCase useCase) *Handler {
	return &Handler{useCase: useCase}
}

func (h *Handler) Handle(ctx context.Context, request *tripv1.ListPositionsRequest) (*tripv1.ListPositionsResponse, error) {
	id, err := convert.UUID(request.GetTripId(), "trip_id")
	if err != nil {
		return nil, err
	}
	from, err := convert.Time(request.GetFrom(), "from")
	if err != nil {
		return nil, err
	}
	to, err := convert.Time(request.GetTo(), "to")
	if err != nil {
		return nil, err
	}
	if !from.IsZero() && !to.IsZero() && from.After(to) {
		return nil, &trip.ValidationError{Field: "from", Reason: "must not be after to"}
	}
	if request.GetLimit() < 0 {
		return nil, &trip.ValidationError{Field: "limit", Reason: "must not be negative"}
	}
	positions, err := h.useCase.Execute(ctx, id)
	if err != nil {
		return nil, err
	}
	result := &tripv1.ListPositionsResponse{Positions: make([]*tripv1.Position, 0, len(positions))}
	for _, position := range positions {
		if (!from.IsZero() && position.RecordedAt.Before(from)) || (!to.IsZero() && position.RecordedAt.After(to)) {
			continue
		}
		result.Positions = append(result.Positions, convert.Position(position))
		if request.GetLimit() > 0 && len(result.Positions) >= int(request.GetLimit()) {
			break
		}
	}
	return result, nil
}
