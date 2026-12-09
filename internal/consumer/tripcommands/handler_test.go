package tripcommands

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.uber.org/mock/gomock"

	domaintrip "github.com/sonjiwu2/tripgo/internal/domain/trip"
	"github.com/sonjiwu2/tripgo/internal/infra/kafka"
	"github.com/sonjiwu2/tripgo/internal/model"
)

func setup(t *testing.T) (*Handler, *Mockcreator, *Mockpublisher) {
	t.Helper()
	ctrl := gomock.NewController(t)
	trips, producer := NewMockcreator(ctrl), NewMockpublisher(ctrl)
	handler, err := NewHandler(trips, producer, slog.New(slog.NewTextHandler(io.Discard, nil)), "trip.commands.v1.dlq")
	if err != nil {
		t.Fatal(err)
	}
	return handler, trips, producer
}

func TestHandleCommand(t *testing.T) {
	h, trips, _ := setup(t)
	id, user, driver := uuid.NewString(), uuid.NewString(), uuid.NewString()
	record := &kgo.Record{Topic: "trip.commands.v1", Key: []byte(driver), Value: testCommand(id, user, driver, 0)}
	draft := model.Draft{UserID: user, DriverID: driver, EndLatitude: 3, EndLongitude: 4}
	gomock.InOrder(
		trips.EXPECT().CreateCommand(gomock.Any(), id, draft).Return(true, nil),
		trips.EXPECT().CreateCommand(gomock.Any(), id, draft).Return(false, nil),
	)
	for range 2 {
		if err := h.Handle(t.Context(), record); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDLQ(t *testing.T) {
	invalid := []byte("{")
	for _, tt := range []struct {
		reason      string
		err         error
		wantSendErr bool
	}{
		{reason: reasonInvalidJSON},
		{reason: reasonInvalidJSON, wantSendErr: true},
		{reason: reasonInvalidCommand, err: &domaintrip.FieldError{Field: "price", Reason: "invalid"}},
		{reason: reasonDriverBusy, err: domaintrip.ErrDriverBusy},
		{reason: reasonProcessingError, err: errors.New("db down")},
	} {
		t.Run(tt.reason, func(t *testing.T) {
			h, trips, producer := setup(t)
			id, user, driver := uuid.NewString(), uuid.NewString(), uuid.NewString()
			src := &kgo.Record{
				Topic: "trip.commands.v1", Partition: 2, Offset: 17, Timestamp: time.Now().UTC(), Key: []byte(driver), Value: invalid,
				Headers: []kgo.RecordHeader{{Key: "content-type", Value: []byte("application/json")}},
			}
			if tt.err != nil {
				src.Value = testCommand(id, user, driver, -1)
				trips.EXPECT().CreateCommand(gomock.Any(), id, gomock.Any()).Return(false, tt.err)
			}
			sendErr := errors.New("broker unavailable")
			producer.EXPECT().Send(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, item *kgo.Record) error {
				if item.Topic != "trip.commands.v1.dlq" || !reflect.DeepEqual(item.Key, src.Key) || !reflect.DeepEqual(item.Value, src.Value) || !item.Timestamp.Equal(src.Timestamp) ||
					!reflect.DeepEqual(item.Headers[:1], src.Headers) {
					t.Fatalf("DLQ record = %+v", item)
				}
				headers := kafka.Headers{Record: item}
				for key, want := range map[string]string{
					"dlq.reason": tt.reason, "dlq.original_topic": src.Topic, "dlq.original_partition": "2", "dlq.original_offset": "17",
				} {
					if value := headers.Get(key); value != want {
						t.Errorf("%s = %q, ожидаю %q", key, value, want)
					}
				}
				if headers.Get("dlq.error") == "" {
					t.Error("dlq.error пуст")
				}
				if _, err := time.Parse(time.RFC3339Nano, headers.Get("dlq.occurred_at")); err != nil {
					t.Error(err)
				}
				if tt.wantSendErr {
					return sendErr
				}
				return nil
			})
			err := h.Handle(t.Context(), src)
			if tt.wantSendErr && !errors.Is(err, sendErr) || !tt.wantSendErr && err != nil {
				t.Fatal(err)
			}
			if len(src.Headers) != 1 {
				t.Fatalf("изменились исходные заголовки %v", src.Headers)
			}
		})
	}
}

func TestInvalidCommand(t *testing.T) {
	h, _, producer := setup(t)
	producer.EXPECT().Send(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, item *kgo.Record) error {
		if got := (kafka.Headers{Record: item}).Get("dlq.reason"); got != reasonInvalidCommand {
			t.Fatal(got)
		}
		return nil
	})
	if err := h.Handle(t.Context(), &kgo.Record{Value: []byte("{}")}); err != nil {
		t.Fatal(err)
	}
}

func testCommand(id, user, driver string, price int64) []byte {
	return fmt.Appendf(nil, `{"command_id":%q,"user_id":%q,"driver_id":%q,"price":%d,
 "start_point":{"latitude":0,"longitude":0},"end_point":{"latitude":3,"longitude":4},
 "issued_at":"2026-11-23T12:00:00Z","future_field":true}`, id, user, driver, price)
}
