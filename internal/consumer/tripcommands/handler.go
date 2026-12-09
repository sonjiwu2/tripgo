package tripcommands

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	domaintrip "github.com/sonjiwu2/tripgo/internal/domain/trip"
	"github.com/sonjiwu2/tripgo/internal/infra/kafka"
	"github.com/sonjiwu2/tripgo/internal/model"
)

const (
	reasonInvalidJSON     = "invalid_json"
	reasonInvalidCommand  = "invalid_command"
	reasonDriverBusy      = "driver_busy"
	reasonProcessingError = "processing_error"
)

//go:generate go tool mockgen -source handler.go -destination mocks_test.go -package tripcommands

type creator interface {
	CreateCommand(context.Context, string, model.Draft) (bool, error)
}

type publisher interface {
	Send(context.Context, *kgo.Record) error
}

type Handler struct {
	trips    creator
	producer publisher
	log      *slog.Logger
	dlq      string
	consumed metric.Int64Counter
}

func NewHandler(trips creator, producer publisher, log *slog.Logger, dlq string) (*Handler, error) {
	consumed, err := otel.Meter("tripgo.kafka").Int64Counter("tripgo.commands.consumed", metric.WithUnit("{command}"))
	if err != nil {
		return nil, err
	}
	return &Handler{trips: trips, producer: producer, log: log, dlq: dlq, consumed: consumed}, nil
}

func (h *Handler) Handle(ctx context.Context, record *kgo.Record) error {
	ctx = otel.GetTextMapPropagator().Extract(ctx, kafka.Headers{Record: record})
	ctx, span := otel.Tracer("tripgo.kafka").Start(ctx, "consume", trace.WithSpanKind(trace.SpanKindConsumer), trace.WithAttributes(
		attribute.String("messaging.destination.name", record.Topic),
	))
	defer span.End()

	id, draft, reason, err := decode(record.Value)
	if err != nil {
		return h.reject(ctx, span, record, reason, err)
	}

	inserted, err := h.trips.CreateCommand(ctx, id, draft)
	if err != nil {
		return h.reject(ctx, span, record, reasonFor(err), err)
	}

	result := "ok"
	if !inserted {
		result = "duplicate"
	}
	h.count(ctx, result)
	return nil
}

func (h *Handler) reject(ctx context.Context, span trace.Span, source *kgo.Record, reason string, cause error) error {
	span.RecordError(cause)
	span.SetStatus(codes.Error, reason)
	dead := &kgo.Record{
		Topic: h.dlq, Key: source.Key, Value: source.Value, Timestamp: source.Timestamp,
		Headers: append([]kgo.RecordHeader(nil), source.Headers...),
	}
	dead.Headers = append(dead.Headers,
		header("dlq.reason", reason),
		header("dlq.error", cause.Error()),
		header("dlq.original_topic", source.Topic),
		header("dlq.original_partition", strconv.FormatInt(int64(source.Partition), 10)),
		header("dlq.original_offset", strconv.FormatInt(source.Offset, 10)),
		header("dlq.occurred_at", time.Now().UTC().Format(time.RFC3339Nano)),
	)
	if err := h.producer.Send(ctx, dead); err != nil {
		return fmt.Errorf("не удалось отправить команду в DLQ (%s, партиция %d, оффсет %d): %w", source.Topic, source.Partition, source.Offset, err)
	}

	h.log.ErrorContext(ctx, "команда отправлена в DLQ", "topic", source.Topic, "partition", source.Partition,
		"offset", source.Offset, "reason", reason, "err", cause)
	h.count(ctx, "dlq")
	return nil
}

func (h *Handler) count(ctx context.Context, result string) {
	h.consumed.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
}

func reasonFor(err error) string {
	var field *domaintrip.FieldError
	switch {
	case errors.As(err, &field):
		return reasonInvalidCommand
	case errors.Is(err, domaintrip.ErrDriverBusy):
		return reasonDriverBusy
	default:
		return reasonProcessingError
	}
}

func header(key, value string) kgo.RecordHeader {
	return kgo.RecordHeader{Key: key, Value: []byte(value)}
}
