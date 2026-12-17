package convert_test

import (
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	domaintrip "github.com/sonjiwu2/tripgo/internal/domain/trip"
	tripv1 "github.com/sonjiwu2/tripgo/internal/generated/trip/v1"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/convert"
)

func TestDraftAndTime(t *testing.T) {
	for _, req := range []*tripv1.CreateTripRequest{nil, {StartPoint: &tripv1.Coordinates{}}} {
		if _, err := convert.Draft(req); err == nil {
			t.Fatal("ожидаю ошибку без координат")
		}
	}
	item, err := convert.Draft(&tripv1.CreateTripRequest{
		Price: 1, UserId: "urn:uuid:11111111-1111-1111-1111-111111111111", DriverId: "{22222222-2222-2222-2222-222222222222}",
		StartPoint: &tripv1.Coordinates{Latitude: 12, Longitude: 13},
		EndPoint:   &tripv1.Coordinates{Latitude: 22, Longitude: 23},
	})
	if err != nil || item.StartLatitude != 12 || item.EndLongitude != 23 || item.Price != 1 || item.UserID != "11111111-1111-1111-1111-111111111111" || item.DriverID != "22222222-2222-2222-2222-222222222222" {
		t.Fatalf("Draft = %+v, %v", item, err)
	}
	for _, stamp := range []*timestamppb.Timestamp{nil, timestamppb.New(time.Time{})} {
		at, err := convert.Time("recorded_at", stamp)
		if err != nil || !at.IsZero() {
			t.Fatalf("Time = %v, %v", at, err)
		}
	}
	if _, err := convert.Time("recorded_at", &timestamppb.Timestamp{Nanos: -1}); err == nil {
		t.Fatal("некорректное время принято")
	}
}

func TestTripAndPoint(t *testing.T) {
	zero, at := time.Time{}, time.Now().UTC()
	empty := convert.Trip(domaintrip.Trip{FinishedAt: &zero})
	if empty.GetStartedAt() != nil || empty.GetFinishedAt() != nil || empty.GetLastPositionAt() != nil ||
		empty.GetStatus() != tripv1.TripStatus_TRIP_STATUS_UNSPECIFIED {
		t.Fatalf("Trip = %v", empty)
	}

	item := convert.Trip(domaintrip.Trip{
		ID: "trip", Status: domaintrip.StatusCompleted, StartedAt: at, FinishedAt: &at,
		LastPositionAt: &at, StartLatitude: 12, EndLongitude: 19, Price: 12,
	})
	if item.GetId() != "trip" || item.GetStatus() != tripv1.TripStatus_TRIP_STATUS_COMPLETED || item.GetPrice() != 12 ||
		!item.GetStartedAt().AsTime().Equal(at) || !item.GetFinishedAt().AsTime().Equal(at) ||
		!item.GetLastPositionAt().AsTime().Equal(at) || item.GetStartPoint().GetLatitude() != 12 ||
		item.GetEndPoint().GetLongitude() != 19 {
		t.Fatalf("Trip = %v", item)
	}
	point := convert.Point(domaintrip.Point{ID: 2, Latitude: 1, Longitude: 3, RecordedAt: at})
	if point.GetId() != 2 || point.GetCoordinates().GetLongitude() != 3 || !point.GetRecordedAt().AsTime().Equal(at) {
		t.Fatalf("Point = %v", point)
	}
	if point := convert.Point(domaintrip.Point{}); point.GetRecordedAt() != nil {
		t.Fatalf("Point = %v", point)
	}
}
