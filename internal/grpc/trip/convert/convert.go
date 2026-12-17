package convert

import (
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	domaintrip "github.com/sonjiwu2/tripgo/internal/domain/trip"
	tripv1 "github.com/sonjiwu2/tripgo/internal/generated/trip/v1"
	"github.com/sonjiwu2/tripgo/internal/model"
)

func ID(raw string) (string, error) {
	id, err := uuid.Parse(raw)
	if err != nil || id == uuid.Nil {
		return "", &domaintrip.FieldError{Field: "trip_id", Reason: "некорректный id поездки"}
	}
	return id.String(), nil
}

func Draft(req *tripv1.CreateTripRequest) (model.Draft, error) {
	start, end := req.GetStartPoint(), req.GetEndPoint()
	if start == nil || end == nil {
		return model.Draft{}, &domaintrip.FieldError{Field: "points", Reason: "нужны координаты старта и финиша"}
	}
	user, err := uuid.Parse(req.GetUserId())
	if err != nil {
		return model.Draft{}, &domaintrip.FieldError{Field: "user_id", Reason: "некорректный id пользователя"}
	}
	driver, err := uuid.Parse(req.GetDriverId())
	if err != nil {
		return model.Draft{}, &domaintrip.FieldError{Field: "driver_id", Reason: "некорректный id водителя"}
	}
	return model.Draft{
		UserID: user.String(), DriverID: driver.String(), Price: req.GetPrice(),
		StartLatitude: start.GetLatitude(), StartLongitude: start.GetLongitude(),
		EndLatitude: end.GetLatitude(), EndLongitude: end.GetLongitude(),
	}, nil
}

func Time(field string, stamp *timestamppb.Timestamp) (time.Time, error) {
	if stamp == nil {
		return time.Time{}, nil
	}
	if err := stamp.CheckValid(); err != nil {
		return time.Time{}, &domaintrip.FieldError{Field: field, Reason: "некорректное время"}
	}
	return stamp.AsTime(), nil
}

func Trip(item domaintrip.Trip) *tripv1.Trip {
	state := tripv1.TripStatus_TRIP_STATUS_UNSPECIFIED
	switch item.Status {
	case domaintrip.StatusActive:
		state = tripv1.TripStatus_TRIP_STATUS_ACTIVE
	case domaintrip.StatusCompleted:
		state = tripv1.TripStatus_TRIP_STATUS_COMPLETED
	}
	out := &tripv1.Trip{
		Id: item.ID, UserId: item.UserID, DriverId: item.DriverID, Price: item.Price, Status: state,
		StartPoint: &tripv1.Coordinates{Latitude: item.StartLatitude, Longitude: item.StartLongitude},
		EndPoint:   &tripv1.Coordinates{Latitude: item.EndLatitude, Longitude: item.EndLongitude},
		StartedAt:  timestamp(item.StartedAt),
	}
	if item.FinishedAt != nil {
		out.FinishedAt = timestamp(*item.FinishedAt)
	}
	if item.LastPositionAt != nil {
		out.LastPositionAt = timestamp(*item.LastPositionAt)
	}
	return out
}

func Point(item domaintrip.Point) *tripv1.Position {
	return &tripv1.Position{
		Id: item.ID, TripId: item.TripID, RecordedAt: timestamp(item.RecordedAt),
		Coordinates: &tripv1.Coordinates{Latitude: item.Latitude, Longitude: item.Longitude},
	}
}

func timestamp(at time.Time) *timestamppb.Timestamp {
	if at.IsZero() {
		return nil
	}
	return timestamppb.New(at)
}
