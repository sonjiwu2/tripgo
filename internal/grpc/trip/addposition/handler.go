package addposition

import (
	"context"

	domaintrip "github.com/sonjiwu2/tripgo/internal/domain/trip"
	tripv1 "github.com/sonjiwu2/tripgo/internal/generated/trip/v1"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/contract"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/convert"
)

type Handler struct {
	Points  contract.Saver
	Waiting contract.Waiting
}

func (h Handler) AddPosition(ctx context.Context, req *tripv1.AddPositionRequest) (*tripv1.Position, error) {
	id, err := convert.ID(req.GetTripId())
	if err != nil {
		return nil, err
	}
	coords := req.GetCoordinates()
	if coords == nil {
		return nil, &domaintrip.FieldError{Field: "coordinates", Reason: "нужны координаты"}
	}
	at, err := convert.Time("recorded_at", req.GetRecordedAt())
	if err != nil {
		return nil, err
	}
	item, err := h.Points.Save(ctx, id, coords.GetLatitude(), coords.GetLongitude(), at)
	if err != nil {
		return nil, err
	}
	h.Waiting.Forget(ctx, id)
	return convert.Point(item), nil
}
