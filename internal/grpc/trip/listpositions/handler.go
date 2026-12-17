package listpositions

import (
	"context"

	domaintrip "github.com/sonjiwu2/tripgo/internal/domain/trip"
	tripv1 "github.com/sonjiwu2/tripgo/internal/generated/trip/v1"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/contract"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/convert"
)

type Handler struct{ Points contract.Reader }

func (h Handler) ListPositions(ctx context.Context, req *tripv1.ListPositionsRequest) (*tripv1.ListPositionsResponse, error) {
	id, err := convert.ID(req.GetTripId())
	if err != nil {
		return nil, err
	}
	from, err := convert.Time("from", req.GetFrom())
	if err != nil {
		return nil, err
	}
	to, err := convert.Time("to", req.GetTo())
	if err != nil {
		return nil, err
	}
	if req.GetFrom() != nil && req.GetTo() != nil && from.After(to) {
		return nil, &domaintrip.FieldError{Field: "from", Reason: "начало периода позже конца"}
	}
	limit := int(req.GetLimit())
	if limit < 0 {
		return nil, &domaintrip.FieldError{Field: "limit", Reason: "лимит меньше нуля"}
	}
	items, err := h.Points.List(ctx, id)
	if err != nil {
		return nil, err
	}
	positions := make([]*tripv1.Position, 0)
	for _, item := range items {
		if (req.GetFrom() != nil && item.RecordedAt.Before(from)) || (req.GetTo() != nil && item.RecordedAt.After(to)) {
			continue
		}
		positions = append(positions, convert.Point(item))
		if limit > 0 && len(positions) == limit {
			break
		}
	}
	return &tripv1.ListPositionsResponse{Positions: positions}, nil
}
