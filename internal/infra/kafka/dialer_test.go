package kafka

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestMappedDialer(t *testing.T) {
	t.Parallel()
	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	for _, mapped := range []bool{false, true} {
		address := listener.Addr().String()
		addresses := make(map[string]string)
		if mapped {
			addresses["broker.invalid:9092"] = address
			address = "broker.invalid:9092"
		}
		dial := MappedDialer(addresses, time.Second)
		conn, err := dial(t.Context(), "tcp", address)
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.Close()
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if conn, err := MappedDialer(nil, time.Second)(ctx, "tcp", listener.Addr().String()); err == nil {
		_ = conn.Close()
		t.Error("canceled dial accepted")
	}
}
