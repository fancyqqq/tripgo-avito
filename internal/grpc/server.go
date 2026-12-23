package grpc

import (
	"context"
	"fmt"
	"log/slog"
	"net"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	tripv1 "github.com/fancyqqq/tripgo-avito/internal/generated/trip/v1"
	"github.com/fancyqqq/tripgo-avito/internal/grpc/middleware"
	"github.com/fancyqqq/tripgo-avito/internal/grpc/trip/addposition"
	"github.com/fancyqqq/tripgo-avito/internal/grpc/trip/create"
	"github.com/fancyqqq/tripgo-avito/internal/grpc/trip/finish"
	"github.com/fancyqqq/tripgo-avito/internal/grpc/trip/get"
	"github.com/fancyqqq/tripgo-avito/internal/grpc/trip/listpositions"
)

type Server struct {
	tripv1.UnimplementedTripServiceServer
	server        *grpc.Server
	health        *health.Server
	create        *create.Handler
	get           *get.Handler
	finish        *finish.Handler
	addPosition   *addposition.Handler
	listPositions *listpositions.Handler
}

func NewServer(createCase createUseCase, getCase, finishCase tripUseCase, positionCase positionUseCase, listCase listUseCase,
	logger *slog.Logger, meter metric.Meter, tracer trace.Tracer, propagator propagation.TextMapPropagator,
) (*Server, error) {
	interceptors, err := middleware.Interceptors(logger, meter, tracer, propagator)
	if err != nil {
		return nil, fmt.Errorf("init grpc interceptors: %w", err)
	}
	s := &Server{
		server: grpc.NewServer(grpc.ChainUnaryInterceptor(interceptors...)), health: health.NewServer(),
		create: create.New(createCase), get: get.New(getCase), finish: finish.New(finishCase),
		addPosition: addposition.New(positionCase), listPositions: listpositions.New(listCase),
	}
	tripv1.RegisterTripServiceServer(s.server, s)
	healthv1.RegisterHealthServer(s.server, s.health)
	s.health.SetServingStatus("", healthv1.HealthCheckResponse_SERVING)
	s.health.SetServingStatus(tripv1.TripService_ServiceDesc.ServiceName, healthv1.HealthCheckResponse_SERVING)
	reflection.Register(s.server)
	return s, nil
}

func (s *Server) Serve(listener net.Listener) error {
	return s.server.Serve(listener)
}

func (s *Server) Shutdown(ctx context.Context) error {
	s.health.Shutdown()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.server.GracefulStop()
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		s.server.Stop()
		<-done
		return fmt.Errorf("drain grpc server: %w", ctx.Err())
	}
}

func (s *Server) Close() {
	s.server.Stop()
}

func (s *Server) CreateTrip(ctx context.Context, request *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	return s.create.Handle(ctx, request)
}

func (s *Server) GetTrip(ctx context.Context, request *tripv1.GetTripRequest) (*tripv1.Trip, error) {
	return s.get.Handle(ctx, request)
}

func (s *Server) FinishTrip(ctx context.Context, request *tripv1.FinishTripRequest) (*tripv1.Trip, error) {
	return s.finish.Handle(ctx, request)
}

func (s *Server) AddPosition(ctx context.Context, request *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	return s.addPosition.Handle(ctx, request)
}

func (s *Server) ListPositions(ctx context.Context, request *tripv1.ListPositionsRequest) (*tripv1.ListPositionsResponse, error) {
	return s.listPositions.Handle(ctx, request)
}
