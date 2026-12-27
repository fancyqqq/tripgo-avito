package convert

import (
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/fancyqqq/tripgo-avito/internal/domain/trip"
	tripv1 "github.com/fancyqqq/tripgo-avito/internal/generated/trip/v1"
	"github.com/fancyqqq/tripgo-avito/internal/model"
)

func UUID(value, field string) (uuid.UUID, error) {
	id, err := uuid.Parse(value)
	if err != nil || id == uuid.Nil {
		return uuid.Nil, &trip.ValidationError{Field: field, Reason: "must be a non-zero UUID"}
	}
	return id, nil
}

func Point(value *tripv1.Coordinates, field string) (trip.Point, error) {
	if value == nil {
		return trip.Point{}, &trip.ValidationError{Field: field, Reason: "is required"}
	}
	return trip.Point{Latitude: value.Latitude, Longitude: value.Longitude}, nil
}

func Time(value *timestamppb.Timestamp, field string) (time.Time, error) {
	if value == nil {
		return time.Time{}, nil
	}
	if err := value.CheckValid(); err != nil {
		return time.Time{}, &trip.ValidationError{Field: field, Reason: "must be a valid timestamp"}
	}
	return value.AsTime(), nil
}

func CreateTrip(value *tripv1.CreateTripRequest) (model.CreateTrip, error) {
	userID, err := UUID(value.GetUserId(), "user_id")
	if err != nil {
		return model.CreateTrip{}, err
	}
	driverID, err := UUID(value.GetDriverId(), "driver_id")
	if err != nil {
		return model.CreateTrip{}, err
	}
	start, err := Point(value.GetStartPoint(), "start_point")
	if err != nil {
		return model.CreateTrip{}, err
	}
	end, err := Point(value.GetEndPoint(), "end_point")
	if err != nil {
		return model.CreateTrip{}, err
	}
	return model.CreateTrip{UserID: userID, DriverID: driverID, Start: start, End: end, Price: value.GetPrice()}, nil
}

func CreatePosition(value *tripv1.AddPositionRequest) (model.CreatePosition, error) {
	id, err := UUID(value.GetTripId(), "trip_id")
	if err != nil {
		return model.CreatePosition{}, err
	}
	point, err := Point(value.GetCoordinates(), "coordinates")
	if err != nil {
		return model.CreatePosition{}, err
	}
	recordedAt, err := Time(value.GetRecordedAt(), "recorded_at")
	if err != nil {
		return model.CreatePosition{}, err
	}
	return model.CreatePosition{TripID: id, Coordinates: point, RecordedAt: recordedAt}, nil
}

func timestamp(value time.Time) *timestamppb.Timestamp {
	if value.IsZero() {
		return nil
	}
	return timestamppb.New(value)
}

func optionalTimestamp(value *time.Time) *timestamppb.Timestamp {
	if value == nil {
		return nil
	}
	return timestamp(*value)
}

func Trip(value trip.Trip) *tripv1.Trip {
	state := tripv1.TripStatus_TRIP_STATUS_UNSPECIFIED
	switch value.Status {
	case trip.StatusActive:
		state = tripv1.TripStatus_TRIP_STATUS_ACTIVE
	case trip.StatusCompleted:
		state = tripv1.TripStatus_TRIP_STATUS_COMPLETED
	}
	return &tripv1.Trip{
		Id: value.ID.String(), UserId: value.UserID.String(), DriverId: value.DriverID.String(),
		StartPoint: &tripv1.Coordinates{Latitude: value.StartPoint.Latitude, Longitude: value.StartPoint.Longitude},
		EndPoint:   &tripv1.Coordinates{Latitude: value.EndPoint.Latitude, Longitude: value.EndPoint.Longitude},
		Price:      value.Price, Status: state, StartedAt: timestamp(value.StartedAt),
		FinishedAt: optionalTimestamp(value.FinishedAt), LastPositionAt: optionalTimestamp(value.LastPositionAt),
	}
}

func Position(value trip.Position) *tripv1.Position {
	return &tripv1.Position{
		Id: value.ID, TripId: value.TripID.String(),
		Coordinates: &tripv1.Coordinates{Latitude: value.Coordinates.Latitude, Longitude: value.Coordinates.Longitude},
		RecordedAt:  timestamp(value.RecordedAt),
	}
}
