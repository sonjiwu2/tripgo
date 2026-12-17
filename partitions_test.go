package kafka

import (
	"context"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.uber.org/mock/gomock"
)

type partitionBroker struct {
	committed chan *kgo.Record
	resumed   chan int32
}

func (b partitionBroker) CommitRecords(_ context.Context, records ...*kgo.Record) error {
	for _, record := range records {
		b.committed <- record
	}
	return nil
}

func (b partitionBroker) ResumeFetchPartitions(partitions map[string][]int32) {
	for _, ids := range partitions {
		for _, id := range ids {
			b.resumed <- id
		}
	}
}

func TestConsumerProcessesPartitionsIndependently(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ctx, fail := context.WithCancelCause(ctx)
	defer fail(nil)
	slow := &kgo.Record{Partition: 0, Offset: 0}
	first := &kgo.Record{Partition: 1, Offset: 0}
	next := &kgo.Record{Partition: 1, Offset: 1}
	started, release := make(chan struct{}), make(chan struct{})
	work := NewMockhandler(gomock.NewController(t))
	work.EXPECT().Handle(gomock.Any(), slow).DoAndReturn(func(context.Context, *kgo.Record) error {
		close(started)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	gomock.InOrder(
		work.EXPECT().Handle(gomock.Any(), first).Return(nil),
		work.EXPECT().Handle(gomock.Any(), next).Return(nil),
	)
	consumer := &Consumer{handler: work, timeout: time.Second}
	broker := partitionBroker{committed: make(chan *kgo.Record, 3), resumed: make(chan int32, 3)}
	workers := &partitionWorkers{items: make(map[int32]*partitionWorker)}
	t.Cleanup(workers.stopAll)
	for _, record := range []*kgo.Record{slow, first} {
		workerCtx, stop := context.WithCancel(ctx)
		worker := &partitionWorker{batches: make(chan []*kgo.Record, 1), stop: stop, done: make(chan struct{})}
		workers.items[record.Partition] = worker
		go consumer.runPartition(workerCtx, broker, worker, map[string][]int32{"commands": {record.Partition}}, fail)
		worker.batches <- []*kgo.Record{record}
	}
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for _, record := range []*kgo.Record{first, next} {
		select {
		case got := <-broker.committed:
			if got != record {
				t.Fatalf("оффсет = %v, ожидаю %v", got, record)
			}
		case <-ctx.Done():
			t.Fatal(context.Cause(ctx))
		}
		select {
		case id := <-broker.resumed:
			if id != 1 {
				t.Fatalf("возобновлена партиция %d", id)
			}
		case <-ctx.Done():
			t.Fatal(context.Cause(ctx))
		}
		if record == first {
			workers.items[1].batches <- []*kgo.Record{next}
		}
	}
	close(release)
}
