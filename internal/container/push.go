package container

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"

	"github.com/fancyqqq/tripgo-avito/internal/config"
	"github.com/fancyqqq/tripgo-avito/internal/gateway/push"
)

type pushGateway interface {
	RequestPosition(context.Context, uuid.UUID, uuid.UUID) error
	Close()
}

func newPushGateway(cfg config.PushConfig) (pushGateway, error) {
	switch cfg.Transport {
	case config.PushTransportGRPC:
		return push.NewGRPC(cfg.GRPCAddr, cfg.RequestTimeout, otel.Meter(meterName), otel.Tracer(meterName), otel.GetTextMapPropagator())
	case config.PushTransportHTTP:
		return push.New(cfg.HTTPURL, cfg.RequestTimeout)
	default:
		return nil, fmt.Errorf("unsupported push transport: %s", cfg.Transport)
	}
}
