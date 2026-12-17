package tripcommands

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/sonjiwu2/tripgo/internal/model"
)

type command struct {
	ID       uuid.UUID    `json:"command_id"`
	UserID   uuid.UUID    `json:"user_id"`
	DriverID uuid.UUID    `json:"driver_id"`
	Start    *coordinates `json:"start_point"`
	End      *coordinates `json:"end_point"`
	Price    *int64       `json:"price"`
	IssuedAt time.Time    `json:"issued_at"`
}

type coordinates struct {
	Latitude  *float64 `json:"latitude"`
	Longitude *float64 `json:"longitude"`
}

func (c *coordinates) present() bool {
	return c != nil && c.Latitude != nil && c.Longitude != nil
}

func decode(value []byte) (string, model.Draft, string, error) {
	var cmd command
	if err := json.Unmarshal(value, &cmd); err != nil {
		return "", model.Draft{}, reasonInvalidJSON, fmt.Errorf("не удалось разобрать команду: %w", err)
	}
	if cmd.ID == uuid.Nil || cmd.UserID == uuid.Nil || cmd.DriverID == uuid.Nil || cmd.Price == nil ||
		cmd.IssuedAt.IsZero() || !cmd.Start.present() || !cmd.End.present() {
		return "", model.Draft{}, reasonInvalidCommand, fmt.Errorf("обязательные поля должны быть заполнены")
	}
	return cmd.ID.String(), model.Draft{
		UserID: cmd.UserID.String(), DriverID: cmd.DriverID.String(), Price: *cmd.Price,
		StartLatitude: *cmd.Start.Latitude, StartLongitude: *cmd.Start.Longitude,
		EndLatitude: *cmd.End.Latitude, EndLongitude: *cmd.End.Longitude,
	}, "", nil
}
