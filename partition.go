package kafka

import (
	"context"
	"sync"

	"github.com/twmb/franz-go/pkg/kgo"
)

type partitionClient interface {
	CommitRecords(context.Context, ...*kgo.Record) error
	ResumeFetchPartitions(map[string][]int32)
}

type partitionWorker struct {
	batches chan []*kgo.Record
	stop    context.CancelFunc
	done    chan struct{}
}

type partitionWorkers struct {
	mu    sync.Mutex
	items map[int32]*partitionWorker
}

func (w *partitionWorkers) stop(partitions []int32) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, partition := range partitions {
		if worker := w.items[partition]; worker != nil {
			worker.stop()
		}
	}
	for _, partition := range partitions {
		if worker := w.items[partition]; worker != nil {
			<-worker.done
			delete(w.items, partition)
		}
	}
}

func (w *partitionWorkers) stopAll() {
	w.mu.Lock()
	partitions := make([]int32, 0, len(w.items))
	for partition := range w.items {
		partitions = append(partitions, partition)
	}
	w.mu.Unlock()
	w.stop(partitions)
}

func (c *Consumer) runPartition(ctx context.Context, client partitionClient, worker *partitionWorker, partitions map[string][]int32, fail context.CancelCauseFunc) {
	defer close(worker.done)
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case records := <-worker.batches:
			result := c.processPartition(ctx, records)
			var ready []*kgo.Record
			if result.last != nil {
				ready = append(ready, result.last)
			}
			if err := c.commit(context.WithoutCancel(ctx), client, ready); err != nil {
				fail(err)
				return
			}
			if result.err != nil {
				fail(result.err)
				return
			}
			if ctx.Err() == nil {
				client.ResumeFetchPartitions(partitions)
			}
		}
	}
}
