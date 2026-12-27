package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"go.opentelemetry.io/otel"
	"google.golang.org/grpc"

	"github.com/fancyqqq/tripgo-avito/internal/config"
	"github.com/fancyqqq/tripgo-avito/internal/container"
	"github.com/fancyqqq/tripgo-avito/internal/infra/logging"
	"github.com/fancyqqq/tripgo-avito/internal/infra/telemetry"
)

func main() {
	if err := run(); err != nil {
		service := os.Getenv("OTEL_SERVICE_NAME")
		if service == "" {
			service = "trip-service"
		}
		logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
		logger.Error("service failed", "service", service, "trace_id", "", "span_id", "", "error", err)
		os.Exit(1)
	}
}

func run() (runErr error) {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	logger, err := logging.New(os.Stdout, cfg.LogLevel, cfg.ServiceName)
	if err != nil {
		return fmt.Errorf("init logger: %w", err)
	}

	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		logger.Warn("opentelemetry error", "error", err)
	}))

	appCtx, cancelApp := context.WithCancel(context.Background())
	defer cancelApp()
	ctx, stop := signal.NotifyContext(appCtx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	shutdownTelemetry, err := telemetry.Setup(appCtx)
	if err != nil {
		return fmt.Errorf("init telemetry: %w", err)
	}
	var c *container.Container
	var servers sync.WaitGroup
	defer func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		if c != nil {
			runErr = errors.Join(runErr, shutdown(shutdownCtx, []networkServer{c.HTTPServer, c.GRPCServer}, c.PositionScanner, c.PositionWorkers, c.Close, c.CommandConsumer))
			servers.Wait()
		}
		flushTelemetry(shutdownCtx, logger, shutdownTelemetry)
		if c != nil {
			logger.Info("service stopped")
		}
	}()

	c, err = container.New(ctx, cfg, logger)
	if err != nil {
		return err
	}
	if err := c.PositionWorkers.Start(appCtx); err != nil {
		return fmt.Errorf("start position workers: %w", err)
	}
	if err := c.PositionScanner.Start(appCtx); err != nil {
		return fmt.Errorf("start position scanner: %w", err)
	}
	if err := c.CommandConsumer.Start(appCtx); err != nil {
		return fmt.Errorf("start command consumer: %w", err)
	}
	var listenConfig net.ListenConfig
	grpcListener, err := listenConfig.Listen(ctx, "tcp", cfg.GRPC.Addr)
	if err != nil {
		return fmt.Errorf("listen grpc: %w", err)
	}

	serverErr := make(chan error, 2)
	servers.Go(func() {
		if err := c.HTTPServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- fmt.Errorf("http server: %w", err)
		}
	})
	servers.Go(func() {
		if err := c.GRPCServer.Serve(grpcListener); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			serverErr <- fmt.Errorf("grpc server: %w", err)
		}
	})

	logger.InfoContext(ctx, "service started", "http_addr", cfg.HTTP.Addr, "grpc_addr", cfg.GRPC.Addr)

	select {
	case err := <-serverErr:
		return err
	case <-ctx.Done():
	}

	logger.Info("shutdown signal received")

	return nil
}

func flushTelemetry(ctx context.Context, logger *slog.Logger, shutdown func(context.Context) error) {
	if err := shutdown(ctx); err != nil {
		logger.Warn("telemetry shutdown failed", "error", err)
	}
}
