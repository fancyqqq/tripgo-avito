package convert_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/fancyqqq/tripgo-avito/internal/domain/trip"
	tripv1 "github.com/fancyqqq/tripgo-avito/internal/generated/trip/v1"
	"github.com/fancyqqq/tripgo-avito/internal/grpc/trip/convert"
	"github.com/fancyqqq/tripgo-avito/internal/model"
)

func TestCreateTrip(t *testing.T) {
	t.Parallel()
	userID, driverID := uuid.New(), uuid.New()
	request := &tripv1.CreateTripRequest{
		UserId: userID.String(), DriverId: driverID.String(),
		StartPoint: &tripv1.Coordinates{Latitude: 60, Longitude: 30},
		EndPoint:   &tripv1.Coordinates{Latitude: 61, Longitude: 31}, Price: 1 << 40,
	}
	result, err := convert.CreateTrip(request)
	want := model.CreateTrip{UserID: userID, DriverID: driverID, Start: trip.Point{Latitude: 60, Longitude: 30}, End: trip.Point{Latitude: 61, Longitude: 31}, Price: 1 << 40}
	if err != nil || result != want {
		t.Fatalf("CreateTrip = %+v, %v; want %+v", result, err, want)
	}
	for _, value := range []*tripv1.CreateTripRequest{
		nil,
		{UserId: userID.String(), DriverId: "invalid"},
		{UserId: userID.String(), DriverId: driverID.String()},
		{UserId: userID.String(), DriverId: driverID.String(), StartPoint: &tripv1.Coordinates{}},
	} {
		if _, err := convert.CreateTrip(value); err == nil {
			t.Errorf("accepted %v", value)
		}
	}
}

func TestCreatePosition(t *testing.T) {
	t.Parallel()
	id := uuid.New()
	at := time.Date(2026, 12, 8, 12, 0, 0, 123456789, time.FixedZone("local", 5*60*60))
	request := &tripv1.AddPositionRequest{TripId: id.String(), Coordinates: &tripv1.Coordinates{Latitude: 60, Longitude: 30}, RecordedAt: timestamppb.New(at)}
	result, err := convert.CreatePosition(request)
	want := model.CreatePosition{TripID: id, Coordinates: trip.Point{Latitude: 60, Longitude: 30}, RecordedAt: at.UTC()}
	if err != nil || result != want {
		t.Fatalf("CreatePosition = %+v, %v; want %+v", result, err, want)
	}
	request.RecordedAt = nil
	result, err = convert.CreatePosition(request)
	if err != nil || !result.RecordedAt.IsZero() {
		t.Fatalf("missing timestamp = %+v, %v", result, err)
	}
	for _, value := range []*tripv1.AddPositionRequest{
		nil,
		{TripId: id.String()},
		{TripId: id.String(), Coordinates: &tripv1.Coordinates{}, RecordedAt: &timestamppb.Timestamp{Nanos: -1}},
	} {
		if _, err := convert.CreatePosition(value); err == nil {
			t.Errorf("accepted %v", value)
		}
	}
}

func TestTime(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		value *timestamppb.Timestamp
		want  time.Time
		err   bool
	}{
		{name: "nil"},
		{name: "zero Go time", value: timestamppb.New(time.Time{})},
		{name: "Unix epoch", value: &timestamppb.Timestamp{}, want: time.Unix(0, 0).UTC()},
		{name: "invalid seconds", value: &timestamppb.Timestamp{Seconds: 253402300800}, err: true},
		{name: "invalid nanos", value: &timestamppb.Timestamp{Nanos: 1000000000}, err: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value, err := convert.Time(tc.value, "time")
			if (err != nil) != tc.err || !value.Equal(tc.want) {
				t.Errorf("Time = %v, %v; want %v, error %v", value, err, tc.want, tc.err)
			}
		})
	}
}

func TestTripAndPositionResponses(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 8, 12, 0, 0, 123456789, time.UTC)
	tour := trip.Trip{
		ID: uuid.New(), UserID: uuid.New(), DriverID: uuid.New(), StartPoint: trip.Point{Latitude: 60, Longitude: 30},
		EndPoint: trip.Point{Latitude: 61, Longitude: 31}, Price: 1 << 40,
		StartedAt: at.Add(-time.Hour), FinishedAt: &at, LastPositionAt: &at, Status: trip.StatusCompleted,
	}
	response := convert.Trip(tour)
	if response.Id != tour.ID.String() || response.UserId != tour.UserID.String() || response.DriverId != tour.DriverID.String() ||
		response.Price != tour.Price || response.Status != tripv1.TripStatus_TRIP_STATUS_COMPLETED {
		t.Fatalf("trip response = %v", response)
	}
	in, err := convert.CreateTrip(&tripv1.CreateTripRequest{
		UserId: response.UserId, DriverId: response.DriverId, StartPoint: response.StartPoint, EndPoint: response.EndPoint, Price: response.Price,
	})
	if err != nil || in.UserID != tour.UserID || in.DriverID != tour.DriverID || in.Start != tour.StartPoint || in.End != tour.EndPoint || in.Price != tour.Price {
		t.Fatalf("trip conversion lost data: %+v, %v", in, err)
	}
	for name, pair := range map[string]struct {
		proto *timestamppb.Timestamp
		value time.Time
	}{
		"started":       {proto: response.StartedAt, value: tour.StartedAt},
		"finished":      {proto: response.FinishedAt, value: at},
		"last position": {proto: response.LastPositionAt, value: at},
	} {
		if pair.proto == nil || !pair.proto.AsTime().Equal(pair.value) {
			t.Errorf("%s timestamp changed: %v", name, pair.proto)
		}
	}
	position := trip.Position{ID: 42, TripID: tour.ID, Coordinates: tour.StartPoint, RecordedAt: at}
	out := convert.Position(position)
	back, err := convert.CreatePosition(&tripv1.AddPositionRequest{TripId: out.TripId, Coordinates: out.Coordinates, RecordedAt: out.RecordedAt})
	if err != nil || out.Id != position.ID || !reflect.DeepEqual(back, model.CreatePosition{TripID: position.TripID, Coordinates: position.Coordinates, RecordedAt: at}) {
		t.Fatalf("position conversion lost data: %v, %+v, %v", out, back, err)
	}
}

func TestZeroAndNilResponseTimes(t *testing.T) {
	t.Parallel()
	zero := time.Time{}
	for _, optional := range []*time.Time{nil, &zero} {
		response := convert.Trip(trip.Trip{FinishedAt: optional, LastPositionAt: optional})
		if response.StartedAt != nil || response.FinishedAt != nil || response.LastPositionAt != nil || response.Status != tripv1.TripStatus_TRIP_STATUS_UNSPECIFIED {
			t.Errorf("zero trip = %v", response)
		}
	}
	if position := convert.Position(trip.Position{}); position.RecordedAt != nil {
		t.Errorf("zero position timestamp = %v", position.RecordedAt)
	}
	if response := convert.Trip(trip.Trip{Status: trip.StatusActive}); response.Status != tripv1.TripStatus_TRIP_STATUS_ACTIVE {
		t.Errorf("active trip = %v", response)
	}
}

func TestUUID(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"", "invalid", uuid.Nil.String()} {
		if _, err := convert.UUID(value, "id"); err == nil {
			t.Errorf("accepted UUID %q", value)
		}
	}
}
