package kafka

import (
	"context"
	"errors"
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
	client, err := kgo.NewClient(kgo.SeedBrokers(c.brokers...),
		kgo.ConsumerGroup(c.group), kgo.ConsumeTopics(c.topic),
		kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll(),
	)
	if err != nil {
		return fmt.Errorf("не удалось создать consumer: %w", err)
	}
	defer client.CloseAllowingRebalance()

	for ctx.Err() == nil {
		fetches := client.PollRecords(ctx, pollSize)
		if fetches.IsClientClosed() {
			return nil
		}
		fetched := fetches.Records()
		ready, processErr := c.processBatch(ctx, fetched)
		commitErr := c.commit(context.WithoutCancel(ctx), client, ready)
		client.AllowRebalance()
		if err := errors.Join(processErr, commitErr); err != nil {
			return err
		}

		if fetchErrors := fetches.Errors(); ctx.Err() == nil && len(fetchErrors) > 0 {
			c.log.WarnContext(ctx, "ошибка чтения из брокера", "err", fetchErrors[0].Err)
			if !c.wait(ctx) {
				return nil
			}
		}
	}
	return nil
}

type partitionResult struct {
	last *kgo.Record
	err  error
}

func (c *Consumer) processBatch(ctx context.Context, records []*kgo.Record) ([]*kgo.Record, error) {
	partitions := make(map[int32][]*kgo.Record)
	for _, record := range records {
		partitions[record.Partition] = append(partitions[record.Partition], record)
	}

	results := make(chan partitionResult, len(partitions))
	for _, records := range partitions {
		go func() { results <- c.processPartition(ctx, records) }()
	}
	ready := make([]*kgo.Record, 0, len(partitions))
	var err error
	for range partitions {
		result := <-results
		if result.last != nil {
			ready = append(ready, result.last)
		}
		err = errors.Join(err, result.err)
	}
	return ready, err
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

func (c *Consumer) commit(ctx context.Context, client *kgo.Client, ready []*kgo.Record) error {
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
