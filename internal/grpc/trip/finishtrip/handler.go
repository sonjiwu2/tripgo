package finishtrip

import (
	"context"

	tripv1 "github.com/sonjiwu2/tripgo/internal/generated/trip/v1"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/contract"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/convert"
)

type Handler struct{ Trips contract.Finisher }

func (h Handler) FinishTrip(ctx context.Context, req *tripv1.FinishTripRequest) (*tripv1.Trip, error) {
	id, err := convert.ID(req.GetTripId())
	if err != nil {
		return nil, err
	}
	item, err := h.Trips.Finish(ctx, id)
	if err != nil {
		return nil, err
	}
	return convert.Trip(item), nil
}
