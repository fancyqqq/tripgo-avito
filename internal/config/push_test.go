package config_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/fancyqqq/tripgo-avito/internal/config"
)

func TestPushDefaultsToGRPCWithoutHTTPURL(t *testing.T) {
	setTestEnvironment(t)
	for _, name := range []string{pushTransportEnv, pushURLEnv} {
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(pushGRPCAddrEnv, "localhost:9095")
	cfg, err := config.Load()
	want := config.PushConfig{Transport: config.PushTransportGRPC, GRPCAddr: "localhost:9095", RequestTimeout: time.Second}
	if err != nil || cfg.Push != want {
		t.Fatalf("Push = %+v, %v; want %+v", cfg.Push, err, want)
	}
}

func TestPushGRPCAddressValidation(t *testing.T) {
	for _, value := range []string{"", "localhost", ":9095", "http://localhost:9095", "localhost:0", "localhost:65536", "localhost:grpc"} {
		t.Run(value, func(t *testing.T) {
			setTestEnvironment(t)
			t.Setenv(pushTransportEnv, config.PushTransportGRPC)
			t.Setenv(pushGRPCAddrEnv, value)
			if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), pushGRPCAddrEnv) {
				t.Fatalf("Load = %v, want PUSH_GRPC_ADDR error", err)
			}
		})
	}
	for _, value := range []string{"localhost:9095", "127.0.0.1:19095", "[::1]:9095"} {
		t.Run(value, func(t *testing.T) {
			setTestEnvironment(t)
			t.Setenv(pushTransportEnv, config.PushTransportGRPC)
			t.Setenv(pushGRPCAddrEnv, value)
			cfg, err := config.Load()
			if err != nil || cfg.Push.GRPCAddr != value {
				t.Fatalf("Load = %+v, %v", cfg.Push, err)
			}
		})
	}
}

func TestPushRequiresGRPCAddress(t *testing.T) {
	setTestEnvironment(t)
	t.Setenv(pushTransportEnv, config.PushTransportGRPC)
	if err := os.Unsetenv(pushGRPCAddrEnv); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), pushGRPCAddrEnv) {
		t.Fatalf("Load = %v, want missing PUSH_GRPC_ADDR", err)
	}
}

func TestPushRejectsUnknownTransport(t *testing.T) {
	setTestEnvironment(t)
	t.Setenv(pushTransportEnv, "udp")
	if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), pushTransportEnv) {
		t.Fatalf("Load = %v, want PUSH_TRANSPORT error", err)
	}
}

func TestPushIgnoresInactiveEndpoint(t *testing.T) {
	for _, transport := range []string{config.PushTransportHTTP, config.PushTransportGRPC} {
		t.Run(transport, func(t *testing.T) {
			setTestEnvironment(t)
			t.Setenv(pushTransportEnv, transport)
			if transport == config.PushTransportGRPC {
				t.Setenv(pushGRPCAddrEnv, "localhost:9095")
				t.Setenv(pushURLEnv, "invalid")
			} else {
				t.Setenv(pushGRPCAddrEnv, "invalid")
			}
			if _, err := config.Load(); err != nil {
				t.Fatalf("inactive endpoint prevented startup: %v", err)
			}
		})
	}
}
