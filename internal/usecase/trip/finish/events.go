package finish

import (
	"context"
	"log/slog"

	"github.com/google/uuid"

	"github.com/fancyqqq/tripgo-avito/internal/domain/trip"
)

type PublishingUseCase struct {
	finish    finishUseCase
	publisher completedPublisher
	logger    *slog.Logger
}

func WithEvents(finish finishUseCase, publisher completedPublisher, logger *slog.Logger) *PublishingUseCase {
	return &PublishingUseCase{finish: finish, publisher: publisher, logger: logger}
}

func (u *PublishingUseCase) Execute(ctx context.Context, id uuid.UUID) (trip.Trip, error) {
	completed, err := u.finish.Execute(ctx, id)
	if err != nil {
		return trip.Trip{}, err
	}
	if err := u.publisher.PublishCompleted(ctx, completed); err != nil {
		u.logger.ErrorContext(ctx, "trip completed event publication failed", "trip_id", id, "error", err)
	}
	return completed, nil
}
