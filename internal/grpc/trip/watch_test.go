package trip_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/metadata"

	domaintrip "github.com/sonjiwu2/tripgo/internal/domain/trip"
	tripv1 "github.com/sonjiwu2/tripgo/internal/generated/trip/v1"
)

func TestWatchTelemetry(t *testing.T) {
	previousTracer, previousPropagator := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	spans := tracetest.NewSpanRecorder()
	tracer := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	otel.SetTracerProvider(tracer)
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() {
		otel.SetTracerProvider(previousTracer)
		otel.SetTextMapPropagator(previousPropagator)
		if err := tracer.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	reader := sdkmetric.NewManualReader()
	meters := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		if err := meters.Shutdown(context.WithoutCancel(t.Context())); err != nil {
			t.Error(err)
		}
	})
	duration, err := meters.Meter("test").Float64Histogram("rpc.server.duration")
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	f, _ := setupWithTelemetry(t, slog.New(slog.NewJSONHandler(&logs, nil)), duration)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	const parent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	ctx = metadata.AppendToOutgoingContext(ctx, "traceparent", parent)
	id := uuid.NewString()
	f.getter.EXPECT().Get(gomock.Any(), id).Return(domaintrip.Trip{ID: id, Status: domaintrip.StatusCompleted}, nil)
	stream, err := f.client.WatchTripPositions(ctx, &tripv1.WatchTripPositionsRequest{TripId: id})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	found := false
	for _, span := range spans.Ended() {
		if span.Name() == tripv1.TripService_WatchTripPositions_FullMethodName && span.Parent().IsRemote() &&
			span.Parent().TraceID().String() == "4bf92f3577b34da6a3ce929d0e0e4736" && span.Parent().SpanID().String() == "00f067aa0ba902b7" {
			found = true
		}
	}
	if !found {
		t.Fatal("поток не продолжил входящий трейс")
	}
	var data metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &data); err != nil {
		t.Fatal(err)
	}
	if len(data.ScopeMetrics) != 1 || len(data.ScopeMetrics[0].Metrics) != 1 {
		t.Fatalf("метрики = %+v", data)
	}
	hist := data.ScopeMetrics[0].Metrics[0].Data.(metricdata.Histogram[float64])
	if len(hist.DataPoints) != 1 || hist.DataPoints[0].Count != 1 {
		t.Fatalf("длительности = %+v", hist)
	}
	method, _ := hist.DataPoints[0].Attributes.Value("rpc.method")
	code, _ := hist.DataPoints[0].Attributes.Value("rpc.grpc.status_code")
	if method.AsString() != tripv1.TripService_WatchTripPositions_FullMethodName || code.AsInt64() != 0 {
		t.Fatalf("атрибуты = %v", hist.DataPoints[0].Attributes)
	}
	var entry struct {
		Method string `json:"method"`
		Code   string `json:"code"`
	}
	if err := json.Unmarshal(logs.Bytes(), &entry); err != nil {
		t.Fatal(err)
	}
	if entry.Method != tripv1.TripService_WatchTripPositions_FullMethodName || entry.Code != "OK" {
		t.Fatalf("лог = %+v", entry)
	}
}

func TestWatchFinishDuringLookup(t *testing.T) {
	f, _ := setup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	id := uuid.NewString()
	f.getter.EXPECT().Get(gomock.Any(), id).DoAndReturn(func(context.Context, string) (domaintrip.Trip, error) {
		for i := int64(1); i <= 8; i++ {
			f.live.Publish(domaintrip.Point{ID: i, TripID: id})
		}
		f.live.CloseTrip(id)
		return domaintrip.Trip{ID: id, Status: domaintrip.StatusCompleted}, nil
	})
	stream, err := f.client.WatchTripPositions(ctx, &tripv1.WatchTripPositionsRequest{TripId: id})
	if err != nil {
		t.Fatal(err)
	}
	for i := int64(1); i <= 8; i++ {
		point, err := stream.Recv()
		if err != nil || point.GetId() != i {
			t.Fatalf("точка %d = %v, %v", i, point, err)
		}
	}
	if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}
