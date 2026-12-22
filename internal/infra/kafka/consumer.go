package kafka

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
)

const pollSize = 12

//go:generate go tool mockgen -source consumer.go -destination consumer_mocks_test.go -package kafka
type handler interface {
	Handle(context.Context, *kgo.Record) error
}

type Consumer struct {
	brokers []string
	group   string
	topic   string
	timeout time.Duration
	handler handler
	log     *slog.Logger
}

func NewConsumer(brokers []string, group, topic string, timeout time.Duration, handler handler, log *slog.Logger) *Consumer {
	return &Consumer{brokers: brokers, group: group, topic: topic, timeout: timeout, handler: handler, log: log}
}

func (c *Consumer) Run(ctx context.Context) {
	c.log.InfoContext(ctx, "consumer запущен", "topic", c.topic, "group", c.group)
	defer c.log.InfoContext(ctx, "consumer остановлен", "topic", c.topic, "group", c.group)

	for ctx.Err() == nil {
		err := c.consume(ctx)
		if err == nil {
			return
		}
		c.log.ErrorContext(ctx, "чтение команд прервано", "err", err)
		if !c.wait(ctx) {
			return
		}
	}
}

func (c *Consumer) consume(ctx context.Context) error {
	work, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	workers := &partitionWorkers{items: make(map[int32]*partitionWorker)}
	client, err := kgo.NewClient(kgo.SeedBrokers(c.brokers...),
		kgo.ConsumerGroup(c.group), kgo.ConsumeTopics(c.topic),
		kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll(),
		kgo.OnPartitionsRevoked(func(_ context.Context, client *kgo.Client, partitions map[string][]int32) {
			workers.stop(partitions[c.topic])
			client.ResumeFetchPartitions(partitions)
		}),
		kgo.OnPartitionsLost(func(_ context.Context, client *kgo.Client, partitions map[string][]int32) {
			workers.stop(partitions[c.topic])
			client.ResumeFetchPartitions(partitions)
		}),
	)
	if err != nil {
		return fmt.Errorf("не удалось создать consumer: %w", err)
	}
	defer client.CloseAllowingRebalance()
	defer workers.stopAll()

	for work.Err() == nil {
		fetches := client.PollRecords(work, pollSize)
		if fetches.IsClientClosed() {
			return nil
		}
		fetches.EachPartition(func(partition kgo.FetchTopicPartition) {
			if len(partition.Records) == 0 {
				return
			}
			paused := map[string][]int32{partition.Topic: {partition.Partition}}
			client.PauseFetchPartitions(paused)
			workers.mu.Lock()
			defer workers.mu.Unlock()
			worker := workers.items[partition.Partition]
			if worker == nil {
				workerCtx, stop := context.WithCancel(work)
				worker = &partitionWorker{batches: make(chan []*kgo.Record, 1), stop: stop, done: make(chan struct{})}
				workers.items[partition.Partition] = worker
				go c.runPartition(workerCtx, client, worker, paused, cancel)
			}
			worker.batches <- partition.Records
		})
		client.AllowRebalance()

		if fetchErrors := fetches.Errors(); work.Err() == nil && len(fetchErrors) > 0 {
			c.log.WarnContext(ctx, "ошибка чтения из брокера", "err", fetchErrors[0].Err)
			if !c.wait(work) {
				break
			}
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return context.Cause(work)
}

type partitionResult struct {
	last *kgo.Record
	err  error
}

func (c *Consumer) processPartition(ctx context.Context, records []*kgo.Record) partitionResult {
	var result partitionResult
	for _, record := range records {
		if ctx.Err() != nil {
			break
		}
		if err := c.handler.Handle(context.WithoutCancel(ctx), record); err != nil {
			result.err = err
			break
		}
		result.last = record
	}
	return result
}

func (c *Consumer) commit(ctx context.Context, client partitionClient, ready []*kgo.Record) error {
	if len(ready) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	if err := client.CommitRecords(ctx, ready...); err != nil {
		return fmt.Errorf("не удалось сохранить оффсеты: %w", err)
	}
	return nil
}

func (c *Consumer) wait(ctx context.Context) bool {
	timer := time.NewTimer(c.timeout)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
