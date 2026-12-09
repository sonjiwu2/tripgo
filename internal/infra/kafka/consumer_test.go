package kafka

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.uber.org/mock/gomock"
)

func TestConsumerProcessesPartitionsIndependently(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	slow := &kgo.Record{Partition: 0, Offset: 0}
	next := &kgo.Record{Partition: 0, Offset: 1}
	other := &kgo.Record{Partition: 1, Offset: 0}
	started, release := make(chan struct{}), make(chan struct{}, 1)
	work := NewMockhandler(gomock.NewController(t))
	gomock.InOrder(
		work.EXPECT().Handle(gomock.Any(), slow).DoAndReturn(func(context.Context, *kgo.Record) error {
			close(started)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}),
		work.EXPECT().Handle(gomock.Any(), next).Return(nil),
	)
	work.EXPECT().Handle(gomock.Any(), other).DoAndReturn(func(context.Context, *kgo.Record) error {
		select {
		case <-started:
			release <- struct{}{}
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	consumer := &Consumer{handler: work}
	ready, err := consumer.processBatch(ctx, []*kgo.Record{slow, next, other})
	if err != nil || len(ready) != 2 {
		t.Fatalf("ready = %v, err = %v", ready, err)
	}
	for _, r := range ready {
		if r != next && r != other {
			t.Fatalf("лишняя запись в коммите %v", r)
		}
	}
}

func TestConsumerKeepsOffsetBeforeFailedDLQ(t *testing.T) {
	work := NewMockhandler(gomock.NewController(t))
	saved := &kgo.Record{Offset: 1}
	failed := &kgo.Record{Offset: 2}
	next := &kgo.Record{Offset: 3}
	cause := errors.New("DLQ unavailable")
	gomock.InOrder(
		work.EXPECT().Handle(gomock.Any(), saved).Return(nil),
		work.EXPECT().Handle(gomock.Any(), failed).Return(cause),
	)
	consumer := &Consumer{handler: work}
	ready, err := consumer.processBatch(t.Context(), []*kgo.Record{saved, failed, next})
	if !errors.Is(err, cause) || len(ready) != 1 || ready[0] != saved {
		t.Fatalf("ready = %v, err = %v", ready, err)
	}
}

func TestConsumerFinishesCurrentRecordOnShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	work := NewMockhandler(gomock.NewController(t))
	current := &kgo.Record{Offset: 1}
	next := &kgo.Record{Offset: 2}
	work.EXPECT().Handle(gomock.Any(), current).DoAndReturn(func(workCtx context.Context, _ *kgo.Record) error {
		cancel()
		return workCtx.Err()
	})
	consumer := &Consumer{handler: work}
	ready, err := consumer.processBatch(ctx, []*kgo.Record{current, next})
	if err != nil || len(ready) != 1 || ready[0] != current {
		t.Fatalf("ready = %v, err = %v", ready, err)
	}
}
