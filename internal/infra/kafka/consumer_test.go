package kafka

import (
	"context"
	"errors"
	"testing"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.uber.org/mock/gomock"
)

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
	result := consumer.processPartition(t.Context(), []*kgo.Record{saved, failed, next})
	if !errors.Is(result.err, cause) || result.last != saved {
		t.Fatalf("result = %+v", result)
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
	result := consumer.processPartition(ctx, []*kgo.Record{current, next})
	if result.err != nil || result.last != current {
		t.Fatalf("result = %+v", result)
	}
}
