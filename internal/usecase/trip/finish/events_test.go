package finish_test

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	"github.com/fancyqqq/tripgo-avito/internal/domain/trip"
	"github.com/fancyqqq/tripgo-avito/internal/usecase/trip/finish"
)

func TestPublishingStartsAfterSuccessfulFinishAndPreservesResult(t *testing.T) {
	t.Parallel()
	for _, publishErr := range []error{nil, errors.New("broker unavailable")} {
		t.Run(map[bool]string{true: "publication failed", false: "published"}[publishErr != nil], func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			inner, publisher := NewMockfinishUseCase(ctrl), NewMockcompletedPublisher(ctrl)
			completed := activeTrip(uuid.New())
			completed.Status, completed.FinishedAt = trip.StatusCompleted, &finishedAt
			var logs bytes.Buffer
			useCase := finish.WithEvents(inner, publisher, slog.New(slog.NewJSONHandler(&logs, nil)))
			gomock.InOrder(
				inner.EXPECT().Execute(t.Context(), completed.ID).Return(completed, nil),
				publisher.EXPECT().PublishCompleted(t.Context(), completed).Return(publishErr),
			)
			result, err := useCase.Execute(t.Context(), completed.ID)
			if err != nil || result != completed {
				t.Fatalf("completed trip was lost: %+v, %v", result, err)
			}
			if publishErr == nil && logs.Len() != 0 {
				t.Errorf("unexpected error log: %s", logs.String())
			}
			if publishErr != nil && (!strings.Contains(logs.String(), `"level":"ERROR"`) || !strings.Contains(logs.String(), publishErr.Error())) {
				t.Errorf("publication error not logged at Error: %s", logs.String())
			}
		})
	}
}

func TestFailedFinishDoesNotPublish(t *testing.T) {
	t.Parallel()
	for _, cause := range []error{trip.ErrTripNotFound, trip.ErrTripCompleted, errors.New("commit failed")} {
		ctrl := gomock.NewController(t)
		inner, publisher := NewMockfinishUseCase(ctrl), NewMockcompletedPublisher(ctrl)
		id := uuid.New()
		inner.EXPECT().Execute(t.Context(), id).Return(trip.Trip{}, cause)
		result, err := finish.WithEvents(inner, publisher, slog.New(slog.DiscardHandler)).Execute(t.Context(), id)
		if !errors.Is(err, cause) || result != (trip.Trip{}) {
			t.Errorf("finish error lost: %+v, %v", result, err)
		}
	}
}
