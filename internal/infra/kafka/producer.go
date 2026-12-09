package kafka

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	domaintrip "github.com/sonjiwu2/tripgo/internal/domain/trip"
)

const completedType = "trip.completed"

//go:generate go tool mockgen -source producer.go -destination mocks_test.go -package kafka

type writer interface {
	TryProduce(context.Context, *kgo.Record, func(*kgo.Record, error))
}

type Producer struct {
	kafka     writer
	log       *slog.Logger
	topic     string
	timeout   time.Duration
	duration  metric.Float64Histogram
	published metric.Int64Counter
}

func NewProducer(client writer, log *slog.Logger, topic string, timeout time.Duration) (*Producer, error) {
	meter := otel.Meter("tripgo.kafka")
	duration, err := meter.Float64Histogram("messaging.publish.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, err
	}
	published, err := meter.Int64Counter("tripgo.events.published", metric.WithUnit("{event}"))
	if err != nil {
		return nil, err
	}
	return &Producer{kafka: client, log: log, topic: topic, timeout: timeout, duration: duration, published: published}, nil
}

type TripCompletedEvent struct {
	EventID    string    `json:"event_id"`
	EventType  string    `json:"event_type"`
	TripID     string    `json:"trip_id"`
	UserID     string    `json:"user_id"`
	DriverID   string    `json:"driver_id"`
	Price      int64     `json:"price"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	OccurredAt time.Time `json:"occurred_at"`
}

func (p *Producer) TripCompleted(ctx context.Context, item domaintrip.Trip) {
	event := TripCompletedEvent{
		EventID: uuid.NewString(), EventType: completedType, TripID: item.ID, UserID: item.UserID, DriverID: item.DriverID,
		Price: item.Price, StartedAt: item.StartedAt.UTC(), FinishedAt: item.FinishedAt.UTC(), OccurredAt: time.Now().UTC(),
	}
	result := "ok"
	if err := p.publishEvent(ctx, event); err != nil {
		result = "error"
		p.log.ErrorContext(ctx, "событие о завершении поездки не отправлено", "trip_id", item.ID, "event_id", event.EventID, "err", err)
	}
	p.published.Add(ctx, 1, metric.WithAttributes(attribute.String("event_type", event.EventType), attribute.String("result", result)))
}

func (p *Producer) publishEvent(ctx context.Context, event TripCompletedEvent) error {
	data, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("не удалось собрать событие о завершении: %w", err)
	}
	return p.Send(ctx, &kgo.Record{Topic: p.topic, Key: []byte(event.TripID), Value: data, Headers: []kgo.RecordHeader{
		{Key: "event_type", Value: []byte(event.EventType)},
		{Key: "event_id", Value: []byte(event.EventID)},
		{Key: "content-type", Value: []byte("application/json")},
	}})
}

func (p *Producer) Send(ctx context.Context, record *kgo.Record) error {
	topic := record.Topic
	destination := attribute.String("messaging.destination.name", topic)
	ctx, span := otel.Tracer("tripgo.kafka").Start(ctx, "publish", trace.WithSpanKind(trace.SpanKindProducer), trace.WithAttributes(destination))
	defer span.End()

	headers := Headers{Record: record}
	otel.GetTextMapPropagator().Inject(ctx, headers)
	ctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()

	started := time.Now()
	sent := make(chan error, 1)
	p.kafka.TryProduce(ctx, record, func(_ *kgo.Record, err error) { sent <- err })
	var err error
	select {
	case err = <-sent:
	case <-ctx.Done():
		err = ctx.Err()
	}
	p.duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(destination))
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "publish")
		return fmt.Errorf("публикация в %s: %w", topic, err)
	}
	return nil
}
