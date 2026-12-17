package finish_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"go.uber.org/mock/gomock"

	"github.com/sonjiwu2/tripgo/internal/domain/trip"
	"github.com/sonjiwu2/tripgo/internal/usecase/trip/finish"
)

func TestPublishAfterFinish(t *testing.T) {
	for _, name := range []string{"success", "already completed"} {
		t.Run(name, func(t *testing.T) {
			completed := name == "already completed"
			ctrl := gomock.NewController(t)
			repo, tx := NewMockTripRepository(ctrl), NewMockTxManager(ctrl)
			counter, publisher := NewMockCounter(ctrl), NewMockPublisher(ctrl)
			uc := finish.PublishAfterFinish(finish.New(repo, tx, slog.New(slog.DiscardHandler), counter), publisher)
			item := activeTrip(t)
			if completed {
				item.Status = trip.StatusCompleted
			}
			tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(runTx)
			repo.EXPECT().Find(gomock.Any(), item.ID).Return(item, nil)
			if !completed {
				committed := false
				repo.EXPECT().Complete(gomock.Any(), gomock.Any()).Return(nil)
				counter.EXPECT().Add(gomock.Any(), int64(1)).Do(func(context.Context, int64) { committed = true })
				publisher.EXPECT().TripCompleted(gomock.Any(), gomock.Any()).Do(func(_ context.Context, got trip.Trip) {
					if !committed || got.ID != item.ID || got.Status != trip.StatusCompleted || got.FinishedAt == nil {
						t.Fatalf("published = %+v, committed = %v", got, committed)
					}
				})
			}
			got, err := uc.Finish(t.Context(), item.ID)
			if completed && err != trip.ErrTripCompleted {
				t.Fatal(err)
			}
			if !completed && (err != nil || got.Status != trip.StatusCompleted) {
				t.Fatalf("trip = %+v, err = %v", got, err)
			}
		})
	}
}

func TestFinishDoesNotPublishAfterFailedCommit(t *testing.T) {
	ctrl := gomock.NewController(t)
	repo, tx := NewMockTripRepository(ctrl), NewMockTxManager(ctrl)
	counter, publisher := NewMockCounter(ctrl), NewMockPublisher(ctrl)
	uc := finish.PublishAfterFinish(finish.New(repo, tx, slog.New(slog.DiscardHandler), counter), publisher)
	item := activeTrip(t)
	cause := errors.New("commit failed")
	tx.EXPECT().Do(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, fn func(context.Context) error) error {
		if err := fn(ctx); err != nil {
			return err
		}
		return cause
	})
	repo.EXPECT().Find(gomock.Any(), item.ID).Return(item, nil)
	repo.EXPECT().Complete(gomock.Any(), gomock.Any()).Return(nil)
	if _, err := uc.Finish(t.Context(), item.ID); !errors.Is(err, cause) {
		t.Fatal(err)
	}
}
