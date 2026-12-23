package container

import (
	"testing"
	"time"

	"github.com/fancyqqq/tripgo-avito/internal/config"
	"github.com/fancyqqq/tripgo-avito/internal/gateway/push"
)

func TestPushGatewayTransportSelection(t *testing.T) {
	t.Parallel()
	for _, transport := range []string{config.PushTransportHTTP, config.PushTransportGRPC, "unknown"} {
		t.Run(transport, func(t *testing.T) {
			t.Parallel()
			gateway, err := newPushGateway(config.PushConfig{
				Transport: transport, HTTPURL: "http://localhost:8090", GRPCAddr: "localhost:9095", RequestTimeout: time.Second,
			})
			if transport == "unknown" {
				if err == nil {
					t.Fatal("unsupported transport accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(gateway.Close)
			switch gateway.(type) {
			case *push.Gateway:
				if transport != config.PushTransportHTTP {
					t.Error("HTTP gateway selected for gRPC")
				}
			case *push.GRPCGateway:
				if transport != config.PushTransportGRPC {
					t.Error("gRPC gateway selected for HTTP")
				}
			default:
				t.Fatalf("unexpected gateway %T", gateway)
			}
		})
	}
}
