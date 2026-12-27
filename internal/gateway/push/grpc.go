package push

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pushv1 "github.com/fancyqqq/tripgo-avito/internal/generated/push/v1"
)

type GRPCGateway struct {
	conn           *grpc.ClientConn
	client         pushv1.PushServiceClient
	requestTimeout time.Duration
}

func NewGRPC(address string, requestTimeout time.Duration, meter metric.Meter, tracer trace.Tracer,
	propagator propagation.TextMapPropagator, options ...grpc.DialOption,
) (*GRPCGateway, error) {
	if strings.TrimSpace(address) == "" {
		return nil, fmt.Errorf("push grpc address must not be empty")
	}
	if requestTimeout <= 0 {
		return nil, fmt.Errorf("push request timeout must be greater than zero")
	}
	interceptor, err := clientInterceptor(meter, tracer, propagator)
	if err != nil {
		return nil, fmt.Errorf("init push grpc telemetry: %w", err)
	}
	options = append([]grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDisableRetry(),
		grpc.WithChainUnaryInterceptor(interceptor),
	}, options...)
	conn, err := grpc.NewClient(address, options...)
	if err != nil {
		return nil, fmt.Errorf("init push grpc client: %w", err)
	}
	return &GRPCGateway{conn: conn, client: pushv1.NewPushServiceClient(conn), requestTimeout: requestTimeout}, nil
}

func (g *GRPCGateway) RequestPosition(ctx context.Context, tripID, driverID uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, g.requestTimeout)
	defer cancel()
	_, err := g.client.SendPush(ctx, &pushv1.SendPushRequest{
		RequestId: uuid.NewString(), RecipientId: driverID.String(), Kind: pushv1.PushKind_PUSH_KIND_REQUEST_POSITION,
		Data: map[string]string{"trip_id": tripID.String()},
	})
	if err != nil {
		return &GRPCError{Err: err}
	}
	return nil
}

func (g *GRPCGateway) Close() {
	_ = g.conn.Close()
}
