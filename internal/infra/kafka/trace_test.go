package kafka

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.uber.org/mock/gomock"
)

func TestPublishUsesCurrentTrace(t *testing.T) {
	oldTracer, oldProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	provider := sdktrace.NewTracerProvider()
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	defer func() {
		otel.SetTracerProvider(oldTracer)
		otel.SetTextMapPropagator(oldProp)
		_ = provider.Shutdown(t.Context())
	}()
	ctx, parent := provider.Tracer("test").Start(t.Context(), "parent")
	defer parent.End()
	record := &kgo.Record{Topic: "test"}
	otel.GetTextMapPropagator().Inject(ctx, Headers{Record: record})
	broker := NewMockwriter(gomock.NewController(t))
	broker.EXPECT().TryProduce(gomock.Any(), record, gomock.Any()).Do(func(publishCtx context.Context, r *kgo.Record, done func(*kgo.Record, error)) {
		incoming := otel.GetTextMapPropagator().Extract(t.Context(), Headers{Record: r})
		got, want := trace.SpanContextFromContext(incoming).SpanID(), trace.SpanContextFromContext(publishCtx).SpanID()
		if got != want {
			t.Errorf("Kafka traceparent uses %s, publish span is %s: consume will bypass publish", got, want)
		}
		done(r, nil)
	})
	p, err := NewProducer(broker, slog.New(slog.NewTextHandler(io.Discard, nil)), "test", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Send(ctx, record); err != nil {
		t.Fatal(err)
	}
}
