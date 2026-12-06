package createtrip

import (
	"context"

	tripv1 "github.com/sonjiwu2/tripgo/internal/generated/trip/v1"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/contract"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/convert"
)

type Handler struct{ Trips contract.Creator }

func (h Handler) CreateTrip(ctx context.Context, req *tripv1.CreateTripRequest) (*tripv1.Trip, error) {
	draft, err := convert.Draft(req)
	if err != nil {
		return nil, err
	}
	item, err := h.Trips.Create(ctx, draft)
	if err != nil {
		return nil, err
	}
	return convert.Trip(item), nil
}
