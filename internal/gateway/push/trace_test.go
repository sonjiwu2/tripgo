package push

import (
	"context"
	"net"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pushv1 "github.com/sonjiwu2/tripgo/internal/generated/push/v1"
)

type pushStub struct {
	pushv1.UnimplementedPushServiceServer
}

func (s *pushStub) SendPush(context.Context, *pushv1.SendPushRequest) (*pushv1.SendPushResponse, error) {
	return nil, status.Error(codes.ResourceExhausted, "limit")
}

func TestRequestPositionRecordsStatus(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	var cfg net.ListenConfig
	listener, err := cfg.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	stub := &pushStub{}
	server := grpc.NewServer()
	pushv1.RegisterPushServiceServer(server, stub)
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(listener) }()
	t.Cleanup(func() { server.GracefulStop(); <-done })

	previousTracer := otel.GetTracerProvider()
	spans := tracetest.NewSpanRecorder()
	tracer := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	otel.SetTracerProvider(tracer)
	reader := sdkmetric.NewManualReader()
	meters := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		otel.SetTracerProvider(previousTracer)
		stop, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), time.Second)
		defer cancel()
		if err := tracer.Shutdown(stop); err != nil {
			t.Error(err)
		}
		if err := meters.Shutdown(stop); err != nil {
			t.Error(err)
		}
	})
	duration, err := meters.Meter("test").Float64Histogram("rpc.client.duration")
	if err != nil {
		t.Fatal(err)
	}
	gateway, err := New(listener.Addr().String(), time.Second, duration)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gateway.Close() })

	ctx, parent := tracer.Tracer("test").Start(ctx, "request position")
	defer parent.End()
	if err := gateway.RequestPosition(ctx, "driver", "trip"); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("код gRPC: %v", err)
	}

	ended := spans.Ended()
	if len(ended) != 1 || ended[0].SpanKind() != trace.SpanKindClient || ended[0].Parent().SpanID() != parent.SpanContext().SpanID() {
		t.Fatalf("спаны = %v", ended)
	}

	var data metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &data); err != nil {
		t.Fatal(err)
	}
	hist := data.ScopeMetrics[0].Metrics[0].Data.(metricdata.Histogram[float64])
	attrs := hist.DataPoints[0].Attributes
	gotCode, _ := attrs.Value("rpc.grpc.status_code")
	method, _ := attrs.Value("rpc.method")
	if gotCode.AsInt64() != int64(codes.ResourceExhausted) || method.AsString() != pushv1.PushService_SendPush_FullMethodName {
		t.Fatalf("атрибуты метрики = %v", attrs)
	}
}
