package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	pushv1 "github.com/fancyqqq/tripgo-avito/internal/generated/push/v1"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

func newGRPCGateway(t *testing.T, address string, timeout time.Duration, options ...grpc.DialOption) *GRPCGateway {
	t.Helper()
	gateway, err := NewGRPC(address, timeout, noop.NewMeterProvider().Meter("test"), tracenoop.NewTracerProvider().Tracer("test"), propagation.TraceContext{}, options...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gateway.Close)
	return gateway
}

func TestNewGRPCRejectsInvalidSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		address string
		timeout time.Duration
	}{
		{name: "empty address", timeout: time.Second},
		{name: "whitespace address", address: " ", timeout: time.Second},
		{name: "zero timeout", address: "localhost:9095"},
		{name: "negative timeout", address: "localhost:9095", timeout: -time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gateway, err := NewGRPC(tc.address, tc.timeout, noop.NewMeterProvider().Meter("test"), tracenoop.NewTracerProvider().Tracer("test"), propagation.TraceContext{})
			if err == nil {
				gateway.Close()
				t.Fatal("invalid settings accepted")
			}
		})
	}
}

func TestGRPCRequestPositionContractAndTimeout(t *testing.T) {
	t.Parallel()
	client := NewMockPushServiceClient(gomock.NewController(t))
	gateway := &GRPCGateway{client: client, requestTimeout: time.Second}
	tripID, driverID := uuid.New(), uuid.New()
	previousID := ""
	var requestContext context.Context
	client.EXPECT().SendPush(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, request *pushv1.SendPushRequest, _ ...grpc.CallOption) (*pushv1.SendPushResponse, error) {
		requestContext = ctx
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > gateway.requestTimeout {
			t.Errorf("unexpected deadline: %v", deadline)
		}
		id, err := uuid.Parse(request.RequestId)
		if err != nil || id == uuid.Nil || request.RequestId == previousID {
			t.Errorf("invalid or reused request ID: %q", request.RequestId)
		}
		previousID = request.RequestId
		if request.RecipientId != driverID.String() || request.Kind != pushv1.PushKind_PUSH_KIND_REQUEST_POSITION ||
			len(request.Data) != 1 || request.Data["trip_id"] != tripID.String() || request.Title != "" || request.Body != "" {
			t.Errorf("unexpected request: %v", request)
		}
		return &pushv1.SendPushResponse{MessageId: "grpc-message"}, nil
	}).Times(2)
	for range 2 {
		if err := gateway.RequestPosition(t.Context(), tripID, driverID); err != nil {
			t.Fatal(err)
		}
		if !errors.Is(requestContext.Err(), context.Canceled) {
			t.Error("request context was not released")
		}
	}
}

func TestGRPCPreservesEarlierDeadline(t *testing.T) {
	t.Parallel()
	client := NewMockPushServiceClient(gomock.NewController(t))
	gateway := &GRPCGateway{client: client, requestTimeout: time.Hour}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	want, _ := ctx.Deadline()
	client.EXPECT().SendPush(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, _ *pushv1.SendPushRequest, _ ...grpc.CallOption) (*pushv1.SendPushResponse, error) {
		actual, ok := ctx.Deadline()
		if !ok || !actual.Equal(want) {
			t.Errorf("parent deadline changed: %v, want %v", actual, want)
		}
		return &pushv1.SendPushResponse{}, nil
	})
	if err := gateway.RequestPosition(ctx, uuid.New(), uuid.New()); err != nil {
		t.Fatal(err)
	}
}

func TestGRPCErrorsPreserveCodesAndStructuredLogs(t *testing.T) {
	t.Parallel()
	for _, code := range []codes.Code{codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted} {
		t.Run(code.String(), func(t *testing.T) {
			t.Parallel()
			client := NewMockPushServiceClient(gomock.NewController(t))
			cause := status.Error(code, "push rejected")
			client.EXPECT().SendPush(gomock.Any(), gomock.Any()).Return(nil, cause)
			gateway := &GRPCGateway{client: client, requestTimeout: time.Second}
			err := gateway.RequestPosition(t.Context(), uuid.New(), uuid.New())
			var rpcError *GRPCError
			if !errors.As(err, &rpcError) || !errors.Is(err, cause) || status.Code(err) != code {
				t.Fatalf("error code or cause lost: %v", err)
			}
			var logs bytes.Buffer
			slog.New(slog.NewJSONHandler(&logs, nil)).Warn("position request failed", "error", err)
			var record struct {
				Error struct {
					Code    string `json:"rpc.grpc.status_code"`
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
				t.Fatal(err)
			}
			if record.Error.Code != code.String() || record.Error.Message != rpcError.Error() {
				t.Errorf("unexpected log: %s", logs.String())
			}
		})
	}
}

type pushServer struct {
	pushv1.UnimplementedPushServiceServer
	send func(context.Context, *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error)
}

func (s *pushServer) SendPush(ctx context.Context, request *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
	return s.send(ctx, request)
}

func localGRPCGateway(t *testing.T, timeout time.Duration, handler func(context.Context, *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error)) (*GRPCGateway, *atomic.Int64) {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer(grpc.WaitForHandlers(true))
	pushv1.RegisterPushServiceServer(server, &pushServer{send: handler})
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		if err := <-done; err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			t.Errorf("serve: %v", err)
		}
	})
	dials := &atomic.Int64{}
	gateway := newGRPCGateway(t, "passthrough:///test", timeout, grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
		dials.Add(1)
		return listener.DialContext(ctx)
	}))
	return gateway, dials
}

func TestGRPCReusesConnectionForConcurrentCalls(t *testing.T) {
	t.Parallel()
	var calls atomic.Int64
	gateway, dials := localGRPCGateway(t, 5*time.Second, func(context.Context, *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
		calls.Add(1)
		return &pushv1.SendPushResponse{MessageId: "grpc-message"}, nil
	})
	if err := gateway.RequestPosition(t.Context(), uuid.New(), uuid.New()); err != nil {
		t.Fatal(err)
	}
	const parallelCalls = 12
	results := make(chan error, parallelCalls)
	var joined sync.WaitGroup
	for range parallelCalls {
		joined.Go(func() { results <- gateway.RequestPosition(t.Context(), uuid.New(), uuid.New()) })
	}
	joined.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	if dials.Load() != 1 || calls.Load() != parallelCalls+1 {
		t.Errorf("connections = %d, calls = %d", dials.Load(), calls.Load())
	}
}

func TestGRPCRequestTimeoutCancelsServerWork(t *testing.T) {
	t.Parallel()
	finished := make(chan struct{})
	gateway, _ := localGRPCGateway(t, 200*time.Millisecond, func(ctx context.Context, _ *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
		defer close(finished)
		<-ctx.Done()
		return nil, status.FromContextError(ctx.Err()).Err()
	})
	err := gateway.RequestPosition(t.Context(), uuid.New(), uuid.New())
	if status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("timeout = %v", err)
	}
	waitForRPC(t, finished)
}

func TestGRPCCancellationAndCloseCancelServerWork(t *testing.T) {
	t.Parallel()
	for _, closeConnection := range []bool{false, true} {
		t.Run(map[bool]string{false: "caller canceled", true: "connection closed"}[closeConnection], func(t *testing.T) {
			t.Parallel()
			started, finished := make(chan struct{}), make(chan struct{})
			gateway, _ := localGRPCGateway(t, 5*time.Second, func(ctx context.Context, _ *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
				defer close(finished)
				close(started)
				<-ctx.Done()
				return nil, status.FromContextError(ctx.Err()).Err()
			})
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			result := make(chan error, 1)
			go func() { result <- gateway.RequestPosition(ctx, uuid.New(), uuid.New()) }()
			waitForRPC(t, started)
			if closeConnection {
				gateway.Close()
			} else {
				cancel()
			}
			if err := <-result; status.Code(err) != codes.Canceled {
				t.Errorf("cancel = %v", err)
			}
			waitForRPC(t, finished)
		})
	}
}

func TestGRPCDoesNotRetryRejectedRequests(t *testing.T) {
	t.Parallel()
	for _, code := range []codes.Code{codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted} {
		t.Run(code.String(), func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int64
			gateway, _ := localGRPCGateway(t, 5*time.Second, func(context.Context, *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
				calls.Add(1)
				return nil, status.Error(code, "push rejected")
			})
			if err := gateway.RequestPosition(t.Context(), uuid.New(), uuid.New()); status.Code(err) != code {
				t.Errorf("code = %v, want %v", err, code)
			}
			if calls.Load() != 1 {
				t.Errorf("attempts = %d, want 1", calls.Load())
			}
		})
	}
}

func waitForRPC(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for RPC event")
	case <-t.Context().Done():
		t.Fatal("test canceled")
	}
}
