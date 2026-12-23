package config

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"time"
)

const (
	PushTransportGRPC = "grpc"
	PushTransportHTTP = "http"
)

type PushConfig struct {
	Transport      string        `env:"PUSH_TRANSPORT" envDefault:"grpc"`
	GRPCAddr       string        `env:"PUSH_GRPC_ADDR"`
	HTTPURL        string        `env:"PUSH_HTTP_URL"`
	RequestTimeout time.Duration `env:"PUSH_REQUEST_TIMEOUT" envDefault:"1s"`
}

func (c PushConfig) validate() error {
	if c.RequestTimeout <= 0 {
		return fmt.Errorf("PUSH_REQUEST_TIMEOUT must be greater than zero")
	}
	switch c.Transport {
	case PushTransportGRPC:
		return c.validateGRPC()
	case PushTransportHTTP:
		return c.validateHTTP()
	default:
		return fmt.Errorf("PUSH_TRANSPORT must be grpc or http")
	}
}

func (c PushConfig) validateGRPC() error {
	host, port, err := net.SplitHostPort(c.GRPCAddr)
	if err != nil || host == "" {
		return fmt.Errorf("PUSH_GRPC_ADDR must be a host:port address")
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return fmt.Errorf("PUSH_GRPC_ADDR port must be between 1 and 65535")
	}
	return nil
}

func (c PushConfig) validateHTTP() error {
	endpoint, err := url.Parse(c.HTTPURL)
	if err != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.Hostname() == "" {
		return fmt.Errorf("PUSH_HTTP_URL must be an absolute HTTP or HTTPS URL with a hostname")
	}

	if port := endpoint.Port(); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return fmt.Errorf("PUSH_HTTP_URL port must be between 1 and 65535")
		}
	}

	return nil
}
