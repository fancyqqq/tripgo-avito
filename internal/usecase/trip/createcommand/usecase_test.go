package createcommand

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	"github.com/fancyqqq/tripgo-avito/internal/model"
)

func TestCommandTransaction(t *testing.T) {
	t.Parallel()
	failure := errors.New("database failure")
	for _, tc := range []struct {
		name                           string
		duplicate                      bool
		claimErr, createErr, commitErr error
	}{
		{name: "create"},
		{name: "duplicate", duplicate: true},
		{name: "claim fails", claimErr: failure},
		{name: "create fails", createErr: failure},
		{name: "commit fails", commitErr: failure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			create, inbox, tx := NewMockcreateUseCase(ctrl), NewMockinbox(ctrl), NewMocktxManager(ctrl)
			command := model.CreateTripCommand{CommandID: uuid.New(), Trip: model.CreateTrip{UserID: uuid.New(), DriverID: uuid.New(), Price: 500}}
			type key struct{}
			txCtx := context.WithValue(t.Context(), key{}, true)
			tx.EXPECT().Do(t.Context(), gomock.Any()).DoAndReturn(func(_ context.Context, fn func(context.Context) error) error {
				if err := fn(txCtx); err != nil {
					return err
				}
				return tc.commitErr
			})
			var reserved uuid.UUID
			inbox.EXPECT().Claim(txCtx, command.CommandID, gomock.Any()).DoAndReturn(func(_ context.Context, _, id uuid.UUID) (bool, error) {
				reserved = id
				if id == uuid.Nil {
					t.Error("trip ID was not reserved")
				}
				return !tc.duplicate, tc.claimErr
			})
			if !tc.duplicate && tc.claimErr == nil {
				create.EXPECT().Execute(txCtx, gomock.Any()).DoAndReturn(func(_ context.Context, in model.CreateTrip) (model.CreateTripResult, error) {
					want := command.Trip
					want.ID = reserved
					if in != want {
						t.Errorf("create input = %+v, want %+v", in, want)
					}
					return model.CreateTripResult{}, tc.createErr
				})
			}
			duplicate, err := New(create, inbox, tx).Execute(t.Context(), command)
			wantError := tc.claimErr != nil || tc.createErr != nil || tc.commitErr != nil
			if (err != nil) != wantError || (!wantError && duplicate != tc.duplicate) || (wantError && !errors.Is(err, failure)) {
				t.Fatalf("result = %v, %v", duplicate, err)
			}
		})
	}
}

func TestCommandIDRequired(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	uc := New(NewMockcreateUseCase(ctrl), NewMockinbox(ctrl), NewMocktxManager(ctrl))
	if _, err := uc.Execute(t.Context(), model.CreateTripCommand{}); err == nil {
		t.Fatal("empty command ID accepted")
	}
}
