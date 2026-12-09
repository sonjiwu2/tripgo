package kafka

import (
	"context"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

func WatchLag(client *kgo.Client, group, topic string, timeout time.Duration) error {
	admin := kadm.NewClient(client)
	meter := otel.Meter("tripgo.kafka")
	gauge, err := meter.Int64ObservableGauge("tripgo.consumer.lag", metric.WithUnit("{message}"))
	if err != nil {
		return err
	}

	_, err = meter.RegisterCallback(func(ctx context.Context, obs metric.Observer) error {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		lags, err := admin.Lag(ctx, group)
		if err != nil {
			return nil
		}
		state := lags[group]
		if err := state.Error(); err != nil {
			return nil
		}
		partitions := state.Lag[topic]
		if len(partitions) == 0 {
			return nil
		}

		var total int64
		for _, partition := range partitions {
			if partition.Err != nil {
				return nil
			}
			total += partition.Lag
		}
		obs.ObserveInt64(gauge, total)
		return nil
	}, gauge)
	return err
}
