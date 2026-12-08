package push

import (
	"fmt"
	"log/slog"

	"google.golang.org/grpc/status"
)

type HTTPError struct {
	StatusCode int
	RetryAfter string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("push service returned HTTP %d", e.StatusCode)
}

type TransportError struct {
	Err error
}

func (e *TransportError) Error() string {
	return fmt.Sprintf("push transport: %v", e.Err)
}

func (e *TransportError) Unwrap() error {
	return e.Err
}

type GRPCError struct {
	Err error
}

func (e *GRPCError) Error() string {
	return fmt.Sprintf("request driver position: %v", e.Err)
}

func (e *GRPCError) Unwrap() error {
	return e.Err
}

func (e *GRPCError) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("message", e.Error()),
		slog.String("rpc.grpc.status_code", status.Code(e.Err).String()),
	)
}
