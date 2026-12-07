package create_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/google/uuid"
	"go.uber.org/mock/gomock"

	"github.com/sonjiwu2/tripgo/internal/domain/trip"
	"github.com/sonjiwu2/tripgo/internal/usecase/trip/create"
)

func TestCreateCommand(t *testing.T) {
	const (
		created = "created"
		invalid = "invalid"
	)
	for _, name := range []string{created, "duplicate", "inbox error", "save error", "commit error", invalid} {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			repo, tx := NewMockTripRepository(ctrl), NewMockTxManager(ctrl)
			inbox, counter := NewMockInbox(ctrl), NewMockCounter(ctrl)
			uc := create.ForCommands(create.New(repo, tx, slog.New(slog.DiscardHandler), counter), inbox)
			id, draft := uuid.NewString(), sampleDraft()
			cause := errors.New("db unavailable")
			var wantErr error
			if name == invalid {
				draft.Price = -1
			} else {
				tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
					if err := fn(ctx); err != nil {
						return err
					}
					if name == "commit error" {
						return cause
					}
					return nil
				})
				remember := inbox.EXPECT().RememberCommand(gomock.Any(), id, gomock.Any())
				switch name {
				case "duplicate":
					remember.Return(false, nil)
				case "inbox error":
					remember.Return(false, cause)
					wantErr = cause
				default:
					var tripID string
					remember.DoAndReturn(func(_ context.Context, _, savedID string) (bool, error) {
						tripID = savedID
						return true, nil
					})
					repo.EXPECT().Save(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, item trip.Trip) error {
						if item.ID != tripID || item.DriverID != draft.DriverID {
							t.Fatalf("trip = %+v, inbox trip = %s", item, tripID)
						}
						if name == "save error" {
							return cause
						}
						return nil
					})
					if name == created {
						counter.EXPECT().Add(gomock.Any(), int64(1))
					} else {
						wantErr = cause
					}
				}
			}
			inserted, err := uc.CreateCommand(t.Context(), id, draft)
			if name == invalid {
				var field *trip.FieldError
				if !errors.As(err, &field) {
					t.Fatal(err)
				}
				return
			}
			if !errors.Is(err, wantErr) || inserted != (name == created) {
				t.Fatalf("inserted = %v, err = %v", inserted, err)
			}
		})
	}
}
