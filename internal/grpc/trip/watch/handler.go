package watch

import (
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"

	domaintrip "github.com/sonjiwu2/tripgo/internal/domain/trip"
	tripv1 "github.com/sonjiwu2/tripgo/internal/generated/trip/v1"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/contract"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/convert"
)

type Handler struct {
	Trips contract.Getter
	Live  *Hub
}

func (h Handler) WatchTripPositions(req *tripv1.WatchTripPositionsRequest, stream grpc.ServerStreamingServer[tripv1.Position]) error {
	id, err := convert.ID(req.GetTripId())
	if err != nil {
		return err
	}
	points, stop, leave := h.Live.Subscribe(id)
	defer leave()

	item, err := h.Trips.Get(stream.Context(), id)
	if err != nil {
		return err
	}
	if item.Status == domaintrip.StatusCompleted {
		h.Live.CloseTrip(id)
	}

	var sending chan error
	for {
		incoming := points
		if sending != nil {
			incoming = nil
		}
		select {
		case <-stream.Context().Done():
			return status.FromContextError(stream.Context().Err()).Err()
		case <-stop:
			return nil
		case point, ok := <-incoming:
			if !ok {
				return nil
			}
			done := make(chan error, 1)
			sending = done
			msg := convert.Point(point)
			go func() {
				done <- stream.Send(msg)
			}()
		case err := <-sending:
			sending = nil
			if err != nil {
				return err
			}
		}
	}
}
