package gettrip

import (
	"context"

	tripv1 "github.com/sonjiwu2/tripgo/internal/generated/trip/v1"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/contract"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/convert"
)

type Handler struct{ Trips contract.Getter }

func (h Handler) GetTrip(ctx context.Context, req *tripv1.GetTripRequest) (*tripv1.Trip, error) {
	id, err := convert.ID(req.GetTripId())
	if err != nil {
		return nil, err
	}
	item, err := h.Trips.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return convert.Trip(item), nil
}
