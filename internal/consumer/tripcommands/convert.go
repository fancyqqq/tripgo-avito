package tripcommands

import (
	"encoding/json/v2"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/fancyqqq/tripgo-avito/internal/domain/trip"
	"github.com/fancyqqq/tripgo-avito/internal/model"
)

type point struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
}

type command struct {
	CommandID uuid.UUID `json:"command_id"`
	UserID    uuid.UUID `json:"user_id"`
	DriverID  uuid.UUID `json:"driver_id"`
	Start     *point    `json:"start_point"`
	End       *point    `json:"end_point"`
	Price     *int64    `json:"price"`
	IssuedAt  time.Time `json:"issued_at"`
}

func parse(body, key []byte) (model.CreateTripCommand, error) {
	var cmd command
	if err := json.Unmarshal(body, &cmd); err != nil {
		return model.CreateTripCommand{}, fmt.Errorf("decode command: %w", err)
	}
	if cmd.CommandID == uuid.Nil || cmd.UserID == uuid.Nil || cmd.DriverID == uuid.Nil || cmd.IssuedAt.IsZero() {
		return model.CreateTripCommand{}, fmt.Errorf("command_id, user_id, driver_id and issued_at are required")
	}
	if string(key) != cmd.DriverID.String() {
		return model.CreateTripCommand{}, fmt.Errorf("message key must match driver_id")
	}
	if cmd.Start == nil || cmd.End == nil || cmd.Start.Latitude == nil || cmd.Start.Longitude == nil || cmd.End.Latitude == nil || cmd.End.Longitude == nil || cmd.Price == nil {
		return model.CreateTripCommand{}, fmt.Errorf("price and both coordinates of start_point and end_point are required")
	}
	return model.CreateTripCommand{CommandID: cmd.CommandID, Trip: model.CreateTrip{
		UserID: cmd.UserID, DriverID: cmd.DriverID, Price: *cmd.Price,
		Start: trip.Point{Latitude: *cmd.Start.Latitude, Longitude: *cmd.Start.Longitude},
		End:   trip.Point{Latitude: *cmd.End.Latitude, Longitude: *cmd.End.Longitude},
	}}, nil
}
