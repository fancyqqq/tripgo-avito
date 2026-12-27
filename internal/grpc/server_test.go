package grpc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	reflectionv1 "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/fancyqqq/tripgo-avito/internal/domain/trip"
	tripv1 "github.com/fancyqqq/tripgo-avito/internal/generated/trip/v1"
	"github.com/fancyqqq/tripgo-avito/internal/grpc/trip/convert"
	"github.com/fancyqqq/tripgo-avito/internal/model"
)

const (
	createTripMethod    = "CreateTrip"
	getTripMethod       = "GetTrip"
	finishTripMethod    = "FinishTrip"
	addPositionMethod   = "AddPosition"
	listPositionsMethod = "ListPositions"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

type observedListener struct {
	net.Listener
	closed chan struct{}
	once   sync.Once
}

func (l *observedListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return l.Listener.Close()
}

type fixture struct {
	server   *Server
	client   tripv1.TripServiceClient
	conn     *grpc.ClientConn
	ctx      context.Context
	listener *observedListener
	create   *MockcreateUseCase
	get      *MocktripUseCase
	finish   *MocktripUseCase
	position *MockpositionUseCase
	list     *MocklistUseCase
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := &fixture{
		create: NewMockcreateUseCase(ctrl), get: NewMocktripUseCase(ctrl), finish: NewMocktripUseCase(ctrl),
		position: NewMockpositionUseCase(ctrl), list: NewMocklistUseCase(ctrl),
	}
	var cancel context.CancelFunc
	f.ctx, cancel = context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	var err error
	f.server, err = NewServer(f.create, f.get, f.finish, f.position, f.list,
		slog.New(slog.DiscardHandler), noop.NewMeterProvider().Meter("test"), tracenoop.NewTracerProvider().Tracer("test"), propagation.TraceContext{})
	if err != nil {
		t.Fatal(err)
	}
	listener := bufconn.Listen(1 << 20)
	f.listener = &observedListener{Listener: listener, closed: make(chan struct{})}
	serveDone := make(chan error, 1)
	go func() { serveDone <- f.server.Serve(f.listener) }()
	t.Cleanup(func() {
		f.server.Close()
		if err := <-serveDone; err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			t.Errorf("serve: %v", err)
		}
	})
	f.conn, err = grpc.NewClient("passthrough:///test", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.conn.Close() })
	f.client = tripv1.NewTripServiceClient(f.conn)
	return f
}

func sampleTrip() trip.Trip {
	now := time.Date(2026, 12, 8, 12, 0, 0, 123000000, time.UTC)
	return trip.Trip{
		ID: uuid.New(), UserID: uuid.New(), DriverID: uuid.New(),
		StartPoint: trip.Point{Latitude: 59.9, Longitude: 30.3}, EndPoint: trip.Point{Latitude: 59.8, Longitude: 30.4},
		Price: 1450, Status: trip.StatusCompleted, StartedAt: now.Add(-time.Hour), FinishedAt: &now, LastPositionAt: &now,
	}
}

func TestMethodsSuccessAndDomainErrors(t *testing.T) {
	t.Parallel()
	for _, method := range []string{createTripMethod, getTripMethod, finishTripMethod, addPositionMethod, listPositionsMethod} {
		for _, result := range []struct {
			name string
			err  error
			code codes.Code
		}{
			{name: "success", code: codes.OK},
			{name: "validation", err: &trip.ValidationError{Field: "price", Reason: "must be non-negative"}, code: codes.InvalidArgument},
			{name: "missing trip", err: trip.ErrTripNotFound, code: codes.NotFound},
			{name: "completed", err: trip.ErrTripCompleted, code: codes.FailedPrecondition},
			{name: "busy driver", err: trip.ErrDriverBusy, code: codes.AlreadyExists},
			{name: "internal", err: errors.New("private SQL connection details"), code: codes.Internal},
		} {
			t.Run(method+"/"+result.name, func(t *testing.T) {
				t.Parallel()
				f := newFixture(t)
				tour := sampleTrip()
				position := trip.Position{ID: 42, TripID: tour.ID, Coordinates: tour.StartPoint, RecordedAt: tour.StartedAt}
				var expected, actual proto.Message
				var wrapped error
				if result.err != nil {
					wrapped = fmt.Errorf("usecase failed: %w", result.err)
				}
				var err error
				switch method {
				case createTripMethod:
					in := model.CreateTrip{UserID: tour.UserID, DriverID: tour.DriverID, Start: tour.StartPoint, End: tour.EndPoint, Price: tour.Price}
					f.create.EXPECT().Execute(gomock.Any(), in).Return(model.CreateTripResult{Trip: tour}, wrapped)
					actual, err = f.client.CreateTrip(f.ctx, &tripv1.CreateTripRequest{
						UserId: tour.UserID.String(), DriverId: tour.DriverID.String(), Price: tour.Price,
						StartPoint: &tripv1.Coordinates{Latitude: tour.StartPoint.Latitude, Longitude: tour.StartPoint.Longitude},
						EndPoint:   &tripv1.Coordinates{Latitude: tour.EndPoint.Latitude, Longitude: tour.EndPoint.Longitude},
					})
					expected = convert.Trip(tour)
				case getTripMethod:
					f.get.EXPECT().Execute(gomock.Any(), tour.ID).Return(tour, wrapped)
					actual, err = f.client.GetTrip(f.ctx, &tripv1.GetTripRequest{TripId: tour.ID.String()})
					expected = convert.Trip(tour)
				case finishTripMethod:
					f.finish.EXPECT().Execute(gomock.Any(), tour.ID).Return(tour, wrapped)
					actual, err = f.client.FinishTrip(f.ctx, &tripv1.FinishTripRequest{TripId: tour.ID.String()})
					expected = convert.Trip(tour)
				case addPositionMethod:
					in := model.CreatePosition{TripID: tour.ID, Coordinates: position.Coordinates, RecordedAt: position.RecordedAt}
					f.position.EXPECT().Execute(gomock.Any(), in).Return(position, wrapped)
					actual, err = f.client.AddPosition(f.ctx, &tripv1.AddPositionRequest{
						TripId:      tour.ID.String(),
						Coordinates: &tripv1.Coordinates{Latitude: position.Coordinates.Latitude, Longitude: position.Coordinates.Longitude},
						RecordedAt:  timestamppb.New(position.RecordedAt),
					})
					expected = convert.Position(position)
				case listPositionsMethod:
					f.list.EXPECT().Execute(gomock.Any(), tour.ID).Return([]trip.Position{position}, wrapped)
					actual, err = f.client.ListPositions(f.ctx, &tripv1.ListPositionsRequest{TripId: tour.ID.String()})
					expected = &tripv1.ListPositionsResponse{Positions: []*tripv1.Position{convert.Position(position)}}
				}
				if status.Code(err) != result.code {
					t.Fatalf("code = %s, want %s: %v", status.Code(err), result.code, err)
				}
				if result.code == codes.OK && !proto.Equal(actual, expected) {
					t.Errorf("response = %v, want %v", actual, expected)
				}
				if result.code == codes.Internal && status.Convert(err).Message() != "internal server error" {
					t.Errorf("internal details exposed: %v", err)
				}
			})
		}
	}
}

func TestInvalidRequestsDoNotReachUseCases(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	id := uuid.NewString()
	invalidTime := &timestamppb.Timestamp{Nanos: -1}
	for _, request := range []struct {
		method string
		body   proto.Message
	}{
		{method: createTripMethod, body: &tripv1.CreateTripRequest{}},
		{method: createTripMethod, body: &tripv1.CreateTripRequest{UserId: id, DriverId: id}},
		{method: getTripMethod, body: &tripv1.GetTripRequest{TripId: "bad-id"}},
		{method: finishTripMethod, body: &tripv1.FinishTripRequest{TripId: uuid.Nil.String()}},
		{method: addPositionMethod, body: &tripv1.AddPositionRequest{TripId: id}},
		{method: addPositionMethod, body: &tripv1.AddPositionRequest{TripId: id, Coordinates: &tripv1.Coordinates{}, RecordedAt: invalidTime}},
		{method: listPositionsMethod, body: &tripv1.ListPositionsRequest{}},
		{method: listPositionsMethod, body: &tripv1.ListPositionsRequest{TripId: id, Limit: -1}},
		{method: listPositionsMethod, body: &tripv1.ListPositionsRequest{TripId: id, From: invalidTime}},
		{method: listPositionsMethod, body: &tripv1.ListPositionsRequest{TripId: id, To: invalidTime}},
		{method: listPositionsMethod, body: &tripv1.ListPositionsRequest{TripId: id, From: timestamppb.New(time.Unix(2, 0)), To: timestamppb.New(time.Unix(1, 0))}},
	} {
		err := f.conn.Invoke(f.ctx, "/tripgo.trip.v1.TripService/"+request.method, request.body, &tripv1.Trip{})
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s(%v) = %v", request.method, request.body, err)
		}
	}
}

func TestListPositionsFiltersAndLimits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	id := uuid.New()
	positions := make([]trip.Position, 5)
	for i := range positions {
		positions[i] = trip.Position{ID: int64(i + 1), TripID: id, RecordedAt: time.Unix(int64(i+1), 0).UTC()}
	}
	f.list.EXPECT().Execute(gomock.Any(), id).Return(positions, nil)
	response, err := f.client.ListPositions(f.ctx, &tripv1.ListPositionsRequest{
		TripId: id.String(), From: timestamppb.New(positions[1].RecordedAt), To: timestamppb.New(positions[3].RecordedAt), Limit: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(response.Positions) != 2 || response.Positions[0].Id != 2 || response.Positions[1].Id != 3 {
		t.Errorf("filtered positions: %v", response)
	}
}

func TestHealthAndReflection(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, service := range []string{"", tripv1.TripService_ServiceDesc.ServiceName} {
		response, err := healthv1.NewHealthClient(f.conn).Check(f.ctx, &healthv1.HealthCheckRequest{Service: service})
		if err != nil || response.GetStatus() != healthv1.HealthCheckResponse_SERVING {
			t.Fatalf("health(%s): %v, %v", service, response, err)
		}
	}
	stream, err := reflectionv1.NewServerReflectionClient(f.conn).ServerReflectionInfo(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(&reflectionv1.ServerReflectionRequest{MessageRequest: &reflectionv1.ServerReflectionRequest_ListServices{ListServices: ""}}); err != nil {
		t.Fatal(err)
	}
	response, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	for _, service := range response.GetListServicesResponse().GetService() {
		if service.Name == tripv1.TripService_ServiceDesc.ServiceName {
			return
		}
	}
	t.Fatal("TripService missing in reflection")
}

func TestGracefulShutdownFinishesCurrentRPC(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	tour := sampleTrip()
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	f.get.EXPECT().Execute(gomock.Any(), tour.ID).DoAndReturn(func(ctx context.Context, _ uuid.UUID) (trip.Trip, error) {
		close(entered)
		select {
		case <-release:
			return tour, nil
		case <-ctx.Done():
			return trip.Trip{}, ctx.Err()
		}
	})
	requestDone := make(chan error, 1)
	go func() {
		response, err := f.client.GetTrip(f.ctx, &tripv1.GetTripRequest{TripId: tour.ID.String()})
		if err == nil && response.Id != tour.ID.String() {
			err = fmt.Errorf("unexpected trip: %v", response)
		}
		requestDone <- err
	}()
	await(t, entered)
	shutdownDone := make(chan error, 1)
	go func() { shutdownDone <- f.server.Shutdown(f.ctx) }()
	await(t, f.listener.closed)
	select {
	case err := <-shutdownDone:
		t.Fatalf("shutdown returned before request completed: %v", err)
	default:
	}
	releaseOnce.Do(func() { close(release) })
	if err := <-requestDone; err != nil {
		t.Errorf("current RPC failed: %v", err)
	}
	if err := <-shutdownDone; err != nil {
		t.Errorf("shutdown: %v", err)
	}
}

func TestShutdownDeadlineCancelsCurrentRPC(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	id := uuid.New()
	entered, exited := make(chan struct{}), make(chan struct{})
	f.get.EXPECT().Execute(gomock.Any(), id).DoAndReturn(func(ctx context.Context, _ uuid.UUID) (trip.Trip, error) {
		defer close(exited)
		close(entered)
		<-ctx.Done()
		return trip.Trip{}, ctx.Err()
	})
	requestDone := make(chan error, 1)
	go func() {
		_, err := f.client.GetTrip(f.ctx, &tripv1.GetTripRequest{TripId: id.String()})
		requestDone <- err
	}()
	await(t, entered)
	ctx, cancel := context.WithDeadline(f.ctx, time.Unix(1, 0))
	defer cancel()
	if err := f.server.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shutdown = %v", err)
	}
	await(t, exited)
	if err := <-requestDone; err == nil {
		t.Fatal("interrupted RPC succeeded")
	}
}

func await(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-t.Context().Done():
		t.Fatal("test canceled")
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server event")
	}
}
