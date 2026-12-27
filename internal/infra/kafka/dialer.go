package kafka

import (
	"context"
	"net"
	"time"
)

func MappedDialer(addresses map[string]string, timeout time.Duration) func(context.Context, string, string) (net.Conn, error) {
	dialer := net.Dialer{Timeout: timeout}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		if mapped, ok := addresses[address]; ok {
			address = mapped
		}
		return dialer.DialContext(ctx, network, address)
	}
}
