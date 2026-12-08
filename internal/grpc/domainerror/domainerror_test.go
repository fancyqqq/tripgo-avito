package domainerror_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/fancyqqq/tripgo-avito/internal/domain/trip"
	"github.com/fancyqqq/tripgo-avito/internal/grpc/domainerror"
)

func TestStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err  error
		code codes.Code
	}{
		{code: codes.OK},
		{err: &trip.ValidationError{Field: "price", Reason: "invalid"}, code: codes.InvalidArgument},
		{err: trip.ErrTripNotFound, code: codes.NotFound},
		{err: trip.ErrTripCompleted, code: codes.FailedPrecondition},
		{err: trip.ErrDriverBusy, code: codes.AlreadyExists},
		{err: errors.New("private SQL connection details"), code: codes.Internal},
		{err: context.Canceled, code: codes.Canceled},
		{err: context.DeadlineExceeded, code: codes.DeadlineExceeded},
		{err: status.Error(codes.Unimplemented, "method not implemented"), code: codes.Unimplemented},
	} {
		err := tc.err
		if err != nil {
			err = fmt.Errorf("wrapped: %w", err)
		}
		result := domainerror.Status(err)
		if status.Code(result) != tc.code {
			t.Errorf("Status(%v) = %v, want %s", tc.err, result, tc.code)
		}
		if tc.code == codes.Internal && status.Convert(result).Message() != "internal server error" {
			t.Errorf("internal details exposed: %v", result)
		}
	}
}
