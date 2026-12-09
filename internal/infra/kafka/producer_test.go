package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/mock/gomock"

	domaintrip "github.com/sonjiwu2/tripgo/internal/domain/trip"
)

func TestTripCompletedEvent(t *testing.T) {
	previousTracer, previousPropagator := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	spans := tracetest.NewSpanRecorder()
	tracer := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	otel.SetTracerProvider(tracer)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(previousTracer)
		otel.SetTextMapPropagator(previousPropagator)
		_ = tracer.Shutdown(context.WithoutCancel(t.Context()))
	})
	ctx, parent := tracer.Tracer("test").Start(t.Context(), "finish")
	defer parent.End()
	broker := NewMockwriter(gomock.NewController(t))
	producer, err := NewProducer(broker, slog.New(slog.NewTextHandler(io.Discard, nil)), "trip.events.v1", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 23, 12, 0, 0, 0, time.FixedZone("MSK", 3*3600))
	end := start.Add(time.Minute)
	item := domaintrip.Trip{
		ID: uuid.NewString(), UserID: uuid.NewString(), DriverID: uuid.NewString(),
		Price: 19, StartedAt: start, FinishedAt: &end,
	}
	var published trace.SpanContext
	broker.EXPECT().TryProduce(gomock.Any(), gomock.Any(), gomock.Any()).Do(
		func(ctx context.Context, r *kgo.Record, done func(*kgo.Record, error)) {
			if r.Topic != "trip.events.v1" || string(r.Key) != item.ID {
				t.Fatalf("record = %+v", r)
			}
			var event TripCompletedEvent
			if err := json.Unmarshal(r.Value, &event); err != nil {
				t.Fatal(err)
			}
			if _, err := uuid.Parse(event.EventID); err != nil {
				t.Fatal(err)
			}
			if event.TripID != item.ID || event.UserID != item.UserID || event.DriverID != item.DriverID || event.Price != item.Price ||
				!event.StartedAt.Equal(start) || !event.FinishedAt.Equal(end) || event.StartedAt.Location() != time.UTC ||
				event.FinishedAt.Location() != time.UTC || event.OccurredAt.IsZero() || event.OccurredAt.Location() != time.UTC {
				t.Fatalf("event = %+v", event)
			}
			headers := Headers{Record: r}
			if event.EventType != completedType || headers.Get("event_type") != completedType ||
				headers.Get("event_id") != event.EventID || headers.Get("content-type") != "application/json" {
				t.Fatalf("headers = %+v", r.Headers)
			}
			published = trace.SpanContextFromContext(ctx)
			incoming := otel.GetTextMapPropagator().Extract(t.Context(), headers)
			if received := trace.SpanContextFromContext(incoming); received.SpanID() != published.SpanID() ||
				received.TraceID() != parent.SpanContext().TraceID() || !received.IsRemote() {
				t.Fatalf("traceparent = %s", headers.Get("traceparent"))
			}
			done(r, errors.New("broker unavailable"))
		},
	)
	producer.TripCompleted(ctx, item)
	ended := spans.Ended()
	if len(ended) != 1 || ended[0].Name() != "publish" || ended[0].SpanContext().SpanID() != published.SpanID() ||
		ended[0].Parent().SpanID() != parent.SpanContext().SpanID() {
		t.Fatalf("spans = %v", ended)
	}
}

func TestSendStopsWaitingForBrokerAtDeadline(t *testing.T) {
	broker := NewMockwriter(gomock.NewController(t))
	producer, err := NewProducer(broker, slog.New(slog.NewTextHandler(io.Discard, nil)), "trip.events.v1", time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}

	var complete func(*kgo.Record, error)
	broker.EXPECT().TryProduce(gomock.Any(), gomock.Any(), gomock.Any()).Do(
		func(_ context.Context, _ *kgo.Record, done func(*kgo.Record, error)) { complete = done },
	)
	record := &kgo.Record{Topic: "trip.events.v1"}
	if err := producer.Send(t.Context(), record); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	complete(record, nil)
}
