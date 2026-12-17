package trip_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"runtime"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/timestamppb"

	domaintrip "github.com/sonjiwu2/tripgo/internal/domain/trip"
	tripv1 "github.com/sonjiwu2/tripgo/internal/generated/trip/v1"
	tripgrpc "github.com/sonjiwu2/tripgo/internal/grpc/trip"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/watch"
	"github.com/sonjiwu2/tripgo/internal/model"
)

type fixture struct {
	client   tripv1.TripServiceClient
	creator  *MockCreator
	getter   *MockGetter
	finisher *MockFinisher
	saver    *MockSaver
	waiting  *MockWaiting
	reader   *MockReader
	live     *watch.Hub
}

func setup(t *testing.T) (fixture, *grpc.ClientConn) {
	t.Helper()
	return setupWithTelemetry(t, slog.New(slog.NewTextHandler(io.Discard, nil)), noop.Float64Histogram{})
}

func setupWithTelemetry(t *testing.T, log *slog.Logger, duration metric.Float64Histogram) (fixture, *grpc.ClientConn) {
	t.Helper()
	ctrl := gomock.NewController(t)
	f := fixture{
		creator: NewMockCreator(ctrl), getter: NewMockGetter(ctrl), finisher: NewMockFinisher(ctrl),
		saver: NewMockSaver(ctrl), waiting: NewMockWaiting(ctrl), reader: NewMockReader(ctrl),
	}
	listener := bufconn.Listen(1 << 20)
	f.live = watch.New()
	server, _ := tripgrpc.New(log, duration, f.creator, f.getter, f.finisher, f.saver, f.waiting, f.reader, f.live)
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(listener) }()
	t.Cleanup(func() { server.GracefulStop(); <-done })
	conn, err := grpc.NewClient("passthrough:///test", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	f.client = tripv1.NewTripServiceClient(conn)
	return f, conn
}

func TestTripMethods(t *testing.T) {
	f, conn := setup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	at := time.Now().UTC()
	id, user, driver := uuid.NewString(), uuid.NewString(), uuid.NewString()
	item := domaintrip.Trip{ID: id, UserID: user, DriverID: driver, Price: 900, Status: domaintrip.StatusActive, StartedAt: at}
	point := domaintrip.Point{ID: 1, TripID: id, Longitude: 2, Latitude: 1, RecordedAt: at}
	coords := &tripv1.Coordinates{Latitude: 1, Longitude: 2}
	create := &tripv1.CreateTripRequest{UserId: user, DriverId: driver, StartPoint: coords, EndPoint: coords, Price: 900}
	add := &tripv1.AddPositionRequest{TripId: id, Coordinates: coords, RecordedAt: timestamppb.New(at)}
	completed := item
	completed.Status = domaintrip.StatusCompleted
	completed.FinishedAt = &at

	f.creator.EXPECT().Create(gomock.Any(), model.Draft{
		UserID: user, DriverID: driver, Price: 900,
		StartLatitude: 1, StartLongitude: 2, EndLatitude: 1, EndLongitude: 2,
	}).Return(item, nil)
	f.getter.EXPECT().Get(gomock.Any(), id).Return(item, nil)
	f.finisher.EXPECT().Finish(gomock.Any(), id).Return(completed, nil)
	f.saver.EXPECT().Save(gomock.Any(), id, 1.0, 2.0, at).Return(point, nil)
	f.waiting.EXPECT().Forget(gomock.Any(), id)
	f.reader.EXPECT().List(gomock.Any(), id).Return([]domaintrip.Point{
		{ID: 2, TripID: id, RecordedAt: at.Add(-time.Second)},
		point,
		{ID: 3, TripID: id, RecordedAt: at},
	}, nil)

	made, err := f.client.CreateTrip(ctx, create)
	if err != nil || made.GetId() != id || made.GetPrice() != 900 {
		t.Fatalf("CreateTrip = %v, %v", made, err)
	}
	got, err := f.client.GetTrip(ctx, &tripv1.GetTripRequest{TripId: id})
	if err != nil || got.GetStatus() != tripv1.TripStatus_TRIP_STATUS_ACTIVE || !got.GetStartedAt().AsTime().Equal(at) {
		t.Fatalf("GetTrip = %v, %v", got, err)
	}
	saved, err := f.client.AddPosition(ctx, add)
	if err != nil || saved.GetId() != point.ID || saved.GetCoordinates().GetLongitude() != 2 {
		t.Fatalf("AddPosition = %v, %v", saved, err)
	}
	list, err := f.client.ListPositions(ctx, &tripv1.ListPositionsRequest{TripId: id, From: timestamppb.New(at), To: timestamppb.New(at), Limit: 1})
	if err != nil || len(list.GetPositions()) != 1 || list.GetPositions()[0].GetId() != point.ID {
		t.Fatalf("ListPositions = %v, %v", list, err)
	}
	done, err := f.client.FinishTrip(ctx, &tripv1.FinishTripRequest{TripId: id})
	if err != nil || done.GetStatus() != tripv1.TripStatus_TRIP_STATUS_COMPLETED || !done.GetFinishedAt().AsTime().Equal(at) {
		t.Fatalf("FinishTrip = %v, %v", done, err)
	}
	health, err := healthv1.NewHealthClient(conn).Check(ctx, &healthv1.HealthCheckRequest{Service: tripv1.TripService_ServiceDesc.ServiceName})
	if err != nil || health.GetStatus() != healthv1.HealthCheckResponse_SERVING {
		t.Fatalf("Check = %v, %v", health, err)
	}
}

func TestListPositionsZeroTimeBoundary(t *testing.T) {
	f, _ := setup(t)
	id := uuid.NewString()
	zero := timestamppb.New(time.Time{})
	now := timestamppb.Now()
	f.reader.EXPECT().List(gomock.Any(), id).Return([]domaintrip.Point{{ID: 1, RecordedAt: time.Now().UTC()}}, nil)
	got, err := f.client.ListPositions(t.Context(), &tripv1.ListPositionsRequest{TripId: id, To: zero})
	if err != nil || len(got.GetPositions()) != 0 {
		t.Fatalf("ListPositions = %v, %v", got, err)
	}
	_, err = f.client.ListPositions(t.Context(), &tripv1.ListPositionsRequest{TripId: id, From: now, To: zero})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("ListPositions = %v", err)
	}
}

func TestTripErrors(t *testing.T) {
	f, _ := setup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	id := uuid.NewString()
	coords := &tripv1.Coordinates{}
	tests := []struct {
		err  error
		code codes.Code
	}{
		{&domaintrip.FieldError{Field: "price", Reason: "invalid"}, codes.InvalidArgument},
		{domaintrip.ErrTripNotFound, codes.NotFound},
		{domaintrip.ErrTripCompleted, codes.FailedPrecondition},
		{domaintrip.ErrDriverBusy, codes.AlreadyExists},
		{errors.New("private db error"), codes.Internal},
	}
	for _, tt := range tests {
		t.Run(tt.code.String(), func(t *testing.T) {
			wrapped := fmt.Errorf("operation: %w", tt.err)
			f.creator.EXPECT().Create(gomock.Any(), gomock.Any()).Return(domaintrip.Trip{}, wrapped)
			f.getter.EXPECT().Get(gomock.Any(), id).Return(domaintrip.Trip{}, wrapped)
			f.finisher.EXPECT().Finish(gomock.Any(), id).Return(domaintrip.Trip{}, wrapped)
			f.saver.EXPECT().Save(gomock.Any(), id, gomock.Any(), gomock.Any(), gomock.Any()).Return(domaintrip.Point{}, wrapped)
			f.reader.EXPECT().List(gomock.Any(), id).Return(nil, wrapped)

			_, createErr := f.client.CreateTrip(ctx, &tripv1.CreateTripRequest{UserId: id, DriverId: id, StartPoint: coords, EndPoint: coords})
			_, getErr := f.client.GetTrip(ctx, &tripv1.GetTripRequest{TripId: id})
			_, finishErr := f.client.FinishTrip(ctx, &tripv1.FinishTripRequest{TripId: id})
			_, addErr := f.client.AddPosition(ctx, &tripv1.AddPositionRequest{TripId: id, Coordinates: coords})
			_, listErr := f.client.ListPositions(ctx, &tripv1.ListPositionsRequest{TripId: id})
			for i, err := range []error{createErr, getErr, finishErr, addErr, listErr} {
				if status.Code(err) != tt.code || status.Convert(err).Message() == "private db error" {
					t.Fatalf("метод %d: %v, ожидаю %v", i, err, tt.code)
				}
			}
		})
	}
	t.Run("invalid id", func(t *testing.T) {
		_, err := f.client.GetTrip(ctx, &tripv1.GetTripRequest{TripId: "bad"})
		if status.Code(err) != codes.InvalidArgument {
			t.Fatal(err)
		}
	})
	t.Run("panic", func(t *testing.T) {
		f.getter.EXPECT().Get(gomock.Any(), id).Do(func(context.Context, string) { panic("private") })
		_, err := f.client.GetTrip(ctx, &tripv1.GetTripRequest{TripId: id})
		if status.Code(err) != codes.Internal {
			t.Fatal(err)
		}
	})
}

func TestWatchTripPositions(t *testing.T) {
	t.Cleanup(func() { goleak.VerifyNone(t) })
	f, _ := setup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	id := uuid.NewString()
	at := time.Now().UTC()

	t.Run("invalid id", func(t *testing.T) {
		stream, err := f.client.WatchTripPositions(ctx, &tripv1.WatchTripPositionsRequest{TripId: "bad"})
		if err == nil {
			_, err = stream.Recv()
		}
		if status.Code(err) != codes.InvalidArgument {
			t.Fatal(err)
		}
	})
	t.Run("not found", func(t *testing.T) {
		f.getter.EXPECT().Get(gomock.Any(), id).Return(domaintrip.Trip{}, domaintrip.ErrTripNotFound)
		stream, err := f.client.WatchTripPositions(ctx, &tripv1.WatchTripPositionsRequest{TripId: id})
		if err == nil {
			_, err = stream.Recv()
		}
		if status.Code(err) != codes.NotFound {
			t.Fatal(err)
		}
	})
	t.Run("finished", func(t *testing.T) {
		f.getter.EXPECT().Get(gomock.Any(), id).Return(domaintrip.Trip{ID: id, Status: domaintrip.StatusCompleted}, nil)
		stream, err := f.client.WatchTripPositions(ctx, &tripv1.WatchTripPositionsRequest{TripId: id})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = stream.Recv(); !errors.Is(err, io.EOF) {
			t.Fatal(err)
		}
	})
	t.Run("point and finish", func(t *testing.T) {
		f.getter.EXPECT().Get(gomock.Any(), id).Return(domaintrip.Trip{ID: id, Status: domaintrip.StatusActive}, nil)
		stream, err := f.client.WatchTripPositions(ctx, &tripv1.WatchTripPositionsRequest{TripId: id})
		if err != nil {
			t.Fatal(err)
		}
		got := make(chan *tripv1.Position, 1)
		failed := make(chan error, 1)
		go func() {
			point, err := stream.Recv()
			if err != nil {
				failed <- err
				return
			}
			got <- point
		}()
		point := domaintrip.Point{ID: 7, TripID: id, Latitude: 1, Longitude: 2, RecordedAt: at}
		for !f.live.Publish(point) {
			select {
			case err := <-failed:
				t.Fatal(err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			default:
				runtime.Gosched()
			}
		}
		select {
		case err := <-failed:
			t.Fatal(err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case item := <-got:
			if item.GetId() != 7 || item.GetCoordinates().GetLongitude() != 2 {
				t.Fatalf("точка = %v", item)
			}
		}
		f.live.CloseTrip(id)
		for {
			_, err := stream.Recv()
			if errors.Is(err, io.EOF) {
				return
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	})
	t.Run("client cancel", func(t *testing.T) {
		another := uuid.NewString()
		f.getter.EXPECT().Get(gomock.Any(), another).Return(domaintrip.Trip{ID: another, Status: domaintrip.StatusActive}, nil)
		watchCtx, stop := context.WithCancel(ctx)
		stream, err := f.client.WatchTripPositions(watchCtx, &tripv1.WatchTripPositionsRequest{TripId: another})
		if err != nil {
			t.Fatal(err)
		}
		marker := domaintrip.Point{ID: 3, TripID: another, Latitude: 1, Longitude: 2, RecordedAt: at}
		for !f.live.Publish(marker) {
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			default:
				runtime.Gosched()
			}
		}
		stop()
		for {
			_, err = stream.Recv()
			if status.Code(err) == codes.Canceled {
				return
			}
			if err != nil {
				t.Fatal(err)
			}
		}
	})
}
