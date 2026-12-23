package createcommand

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/fancyqqq/tripgo-avito/internal/domain/trip"
	"github.com/fancyqqq/tripgo-avito/internal/model"
)

type UseCase struct {
	create createUseCase
	inbox  inbox
	tx     txManager
}

func New(create createUseCase, inbox inbox, tx txManager) *UseCase {
	return &UseCase{create: create, inbox: inbox, tx: tx}
}

func (u *UseCase) Execute(ctx context.Context, command model.CreateTripCommand) (bool, error) {
	if command.CommandID == uuid.Nil {
		return false, &trip.ValidationError{Field: "command_id", Reason: "must be a non-zero UUID"}
	}
	command.Trip.ID = uuid.New()
	command.Trip.IdempotencyKey = nil
	duplicate := false
	err := u.tx.Do(ctx, func(ctx context.Context) error {
		claimed, err := u.inbox.Claim(ctx, command.CommandID, command.Trip.ID)
		if err != nil {
			return err
		}
		if !claimed {
			duplicate = true
			return nil
		}
		_, err = u.create.Execute(ctx, command.Trip)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("create trip from command: %w", err)
	}
	return duplicate, nil
}
