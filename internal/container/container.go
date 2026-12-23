package container

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"

	"github.com/fancyqqq/tripgo-avito/internal/config"
	"github.com/fancyqqq/tripgo-avito/internal/consumer/tripcommands"
	"github.com/fancyqqq/tripgo-avito/internal/gateway/events"
	grpctransport "github.com/fancyqqq/tripgo-avito/internal/grpc"
	httptransport "github.com/fancyqqq/tripgo-avito/internal/http"
	"github.com/fancyqqq/tripgo-avito/internal/http/health"
	"github.com/fancyqqq/tripgo-avito/internal/http/middleware"
	createhandler "github.com/fancyqqq/tripgo-avito/internal/http/trip/create"
	createpositionhandler "github.com/fancyqqq/tripgo-avito/internal/http/trip/createposition"
	finishhandler "github.com/fancyqqq/tripgo-avito/internal/http/trip/finish"
	gethandler "github.com/fancyqqq/tripgo-avito/internal/http/trip/get"
	listpositionshandler "github.com/fancyqqq/tripgo-avito/internal/http/trip/listpositions"
	"github.com/fancyqqq/tripgo-avito/internal/infra/kafka"
	"github.com/fancyqqq/tripgo-avito/internal/infra/postgres"
	"github.com/fancyqqq/tripgo-avito/internal/infra/postgres/transaction"
	"github.com/fancyqqq/tripgo-avito/internal/infra/telemetry"
	"github.com/fancyqqq/tripgo-avito/internal/repository/idempotency"
	positionrepository "github.com/fancyqqq/tripgo-avito/internal/repository/position"
	"github.com/fancyqqq/tripgo-avito/internal/repository/processedcommands"
	triprepository "github.com/fancyqqq/tripgo-avito/internal/repository/trip"
	createusecase "github.com/fancyqqq/tripgo-avito/internal/usecase/trip/create"
	"github.com/fancyqqq/tripgo-avito/internal/usecase/trip/createcommand"
	createpositionusecase "github.com/fancyqqq/tripgo-avito/internal/usecase/trip/createposition"
	finishusecase "github.com/fancyqqq/tripgo-avito/internal/usecase/trip/finish"
	getusecase "github.com/fancyqqq/tripgo-avito/internal/usecase/trip/get"
	listpositionsusecase "github.com/fancyqqq/tripgo-avito/internal/usecase/trip/listpositions"
	"github.com/fancyqqq/tripgo-avito/internal/worker/positions"
)

const meterName = "github.com/fancyqqq/tripgo-avito"

type Container struct {
	HTTPServer      *http.Server
	GRPCServer      *grpctransport.Server
	CommandConsumer *kafka.Consumer
	PositionWorkers *positions.Pool
	PositionScanner *positions.Scanner
	pool            *pgxpool.Pool
	push            pushGateway
	producer        *kafka.Producer
}

func New(ctx context.Context, cfg config.Config, logger *slog.Logger) (*Container, error) {
	pool, err := postgres.NewPool(ctx, cfg.Database)
	if err != nil {
		return nil, fmt.Errorf("init postgres: %w", err)
	}

	now := func() time.Time {
		return time.Now().UTC().Truncate(time.Microsecond)
	}

	meter := otel.Meter(meterName)

	tripMetrics, err := telemetry.NewTripMetrics(meter)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("init trip metrics: %w", err)
	}

	httpMetrics, err := middleware.NewMetrics(meter)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("init http metrics: %w", err)
	}
	requestMetrics, err := telemetry.NewPositionRequestMetrics(meter)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("init position request metrics: %w", err)
	}
	scanMetrics, err := telemetry.NewStaleCheckMetrics(meter)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("init stale check metrics: %w", err)
	}
	eventMetrics, err := telemetry.NewEventMetrics(meter)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("init event metrics: %w", err)
	}
	commandMetrics, err := telemetry.NewCommandMetrics(meter)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("init command metrics: %w", err)
	}
	pushClient, err := newPushGateway(cfg.Push)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("init push gateway: %w", err)
	}
	positionWorkers, err := positions.NewPool(positions.PoolConfig{
		Workers: cfg.Positions.Workers, QueueSize: cfg.Positions.QueueSize, RequestTimeout: cfg.Push.RequestTimeout,
	}, pushClient, requestMetrics, otel.Tracer(meterName), logger)
	if err != nil {
		pushClient.Close()
		pool.Close()
		return nil, fmt.Errorf("init position workers: %w", err)
	}
	if err := telemetry.RegisterPositionPoolMetrics(meter, func() (int, int) {
		state := positionWorkers.Snapshot()
		return state.QueueSize, state.ActiveWorkers
	}); err != nil {
		positionWorkers.Close()
		pushClient.Close()
		pool.Close()
		return nil, fmt.Errorf("init position pool metrics: %w", err)
	}

	txManager := transaction.New(pool)
	tripRepo := triprepository.New(pool, cfg.Database.QueryTimeout)
	positionRepo := positionrepository.New(pool, cfg.Database.QueryTimeout)
	positionScanner, err := positions.NewScanner(positions.ScannerConfig{
		CheckInterval: cfg.Positions.CheckInterval, StaleAfter: cfg.Positions.StaleAfter,
		BatchSize: cfg.Positions.ScanBatchSize,
	}, tripRepo, positionWorkers, scanMetrics, otel.Tracer(meterName), logger, positions.NewTicker)
	if err != nil {
		positionWorkers.Close()
		pushClient.Close()
		pool.Close()
		return nil, fmt.Errorf("init position scanner: %w", err)
	}

	dialer := kafka.MappedDialer(cfg.Broker.DialAddressMap, cfg.Broker.RequestTimeout)
	producer, err := kafka.NewProducer(cfg.Broker.Brokers, cfg.Broker.RequestTimeout, kgo.Dialer(dialer))
	if err != nil {
		positionScanner.Close()
		positionWorkers.Close()
		pushClient.Close()
		pool.Close()
		return nil, fmt.Errorf("init kafka producer: %w", err)
	}
	eventPublisher := events.New(producer, cfg.Broker.EventsTopic, eventMetrics, otel.Tracer(meterName), otel.GetTextMapPropagator(), now)

	createUseCase := createusecase.New(tripRepo, idempotency.NewIdempotencyRepository(pool, cfg.Database.QueryTimeout), txManager, tripMetrics, now)
	getUseCase := getusecase.New(tripRepo)
	finishUseCase := finishusecase.WithEvents(finishusecase.New(tripRepo, txManager, tripMetrics, now), eventPublisher, logger)
	createPositionUseCase := createpositionusecase.New(
		tripRepo, positionRepo, txManager, tripMetrics, positionWorkers, now,
	)
	listPositionsUseCase := listpositionsusecase.New(tripRepo, positionRepo)

	grpcServer, err := grpctransport.NewServer(
		createUseCase, getUseCase, finishUseCase, createPositionUseCase, listPositionsUseCase,
		logger, meter, otel.Tracer(meterName), otel.GetTextMapPropagator(),
	)
	if err != nil {
		positionScanner.Close()
		positionWorkers.Close()
		pushClient.Close()
		pool.Close()
		producer.Close()
		return nil, fmt.Errorf("init grpc server: %w", err)
	}

	commandUseCase := createcommand.New(createUseCase, processedcommands.New(pool, cfg.Database.QueryTimeout), txManager)
	commandHandler := tripcommands.New(commandUseCase, producer, cfg.Broker.DLQTopic, commandMetrics,
		logger, otel.Tracer(meterName), otel.GetTextMapPropagator(), cfg.Broker.CommandTimeout, now)
	commandConsumer, err := kafka.NewConsumer(ctx, kafka.ConsumerConfig{
		Brokers: cfg.Broker.Brokers, Topic: cfg.Broker.CommandsTopic, Group: cfg.Broker.ConsumerGroup,
		Workers: cfg.Broker.Workers, BatchSize: cfg.Broker.BatchSize, RequestTimeout: cfg.Broker.RequestTimeout, LagInterval: cfg.Broker.LagInterval,
	}, commandHandler, commandMetrics, logger, kgo.Dialer(dialer))
	if err != nil {
		grpcServer.Close()
		positionScanner.Close()
		positionWorkers.Close()
		producer.Close()
		pushClient.Close()
		pool.Close()
		return nil, fmt.Errorf("init command consumer: %w", err)
	}

	server := httptransport.NewServer(
		createhandler.New(createUseCase, logger),
		gethandler.New(getUseCase, logger),
		finishhandler.New(finishUseCase, logger, cfg.HTTP.WriteTimeout),
		createpositionhandler.New(createPositionUseCase, logger),
		listpositionshandler.New(listPositionsUseCase, logger),
		health.New(pool, cfg.Database.QueryTimeout, logger),
		logger,
	)

	router := server.Routes()
	handler := middleware.Chain(router,
		middleware.Recover(logger),
		middleware.Tracing(router),
		middleware.Logging(logger),
		httpMetrics.Middleware,
	)

	return &Container{
		HTTPServer: &http.Server{
			Addr:              cfg.HTTP.Addr,
			Handler:           handler,
			ReadTimeout:       cfg.HTTP.ReadTimeout,
			ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout,
			WriteTimeout:      cfg.HTTP.WriteTimeout,
			IdleTimeout:       cfg.HTTP.IdleTimeout,
		},
		GRPCServer:      grpcServer,
		CommandConsumer: commandConsumer,
		pool:            pool,
		push:            pushClient,
		producer:        producer,
		PositionWorkers: positionWorkers,
		PositionScanner: positionScanner,
	}, nil
}

func (c *Container) Close() {
	c.CommandConsumer.Close()
	c.PositionScanner.Close()
	c.PositionWorkers.Close()
	c.producer.Close()
	c.push.Close()
	c.pool.Close()
}
