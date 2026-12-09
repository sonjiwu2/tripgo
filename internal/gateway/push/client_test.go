package push

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric/noop"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pushv1 "github.com/sonjiwu2/tripgo/internal/generated/push/v1"
)

func TestRequestPosition(t *testing.T) {
	for _, code := range []codes.Code{codes.OK, codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted} {
		t.Run(code.String(), func(t *testing.T) {
			client := NewMockPushServiceClient(gomock.NewController(t))
			gateway := &Gateway{client: client, timeout: time.Second, duration: noop.Float64Histogram{}}
			client.EXPECT().SendPush(gomock.Any(), gomock.Any()).DoAndReturn(
				func(ctx context.Context, req *pushv1.SendPushRequest, _ ...grpc.CallOption) (*pushv1.SendPushResponse, error) {
					deadline, ok := ctx.Deadline()
					if !ok || time.Until(deadline) > gateway.timeout {
						t.Error("вызов без нужного таймаута")
					}
					if _, err := uuid.Parse(req.GetRequestId()); err != nil {
						t.Error(err)
					}
					if req.GetKind() != pushv1.PushKind_PUSH_KIND_REQUEST_POSITION || req.GetRecipientId() != "driver" ||
						req.GetData()["trip_id"] != "trip" {
						t.Errorf("SendPush = %v", req)
					}
					return &pushv1.SendPushResponse{}, status.Error(code, code.String())
				},
			)
			if err := gateway.RequestPosition(t.Context(), "driver", "trip"); status.Code(err) != code {
				t.Fatalf("RequestPosition = %v, ожидаю %v", err, code)
			}
		})
	}
}

func TestRequestPositionTimeout(t *testing.T) {
	client := NewMockPushServiceClient(gomock.NewController(t))
	gateway := &Gateway{client: client, timeout: time.Millisecond, duration: noop.Float64Histogram{}}
	client.EXPECT().SendPush(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ *pushv1.SendPushRequest, _ ...grpc.CallOption) (*pushv1.SendPushResponse, error) {
			<-ctx.Done()
			return nil, status.FromContextError(ctx.Err()).Err()
		},
	)
	if err := gateway.RequestPosition(t.Context(), "driver", "trip"); status.Code(err) != codes.DeadlineExceeded {
		t.Fatal(err)
	}
}
