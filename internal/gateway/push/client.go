package push

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pushv1 "github.com/sonjiwu2/tripgo/internal/generated/push/v1"
	"github.com/sonjiwu2/tripgo/internal/infra/telemetry"
)

//go:generate go tool mockgen -destination mocks_test.go -package push github.com/sonjiwu2/tripgo/internal/generated/push/v1 PushServiceClient

type Gateway struct {
	conn     *grpc.ClientConn
	client   pushv1.PushServiceClient
	timeout  time.Duration
	duration metric.Float64Histogram
}

func New(addr string, timeout time.Duration, duration metric.Float64Histogram) (*Gateway, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("не удалось создать gRPC-клиент Push Service: %w", err)
	}
	return &Gateway{conn: conn, client: pushv1.NewPushServiceClient(conn), timeout: timeout, duration: duration}, nil
}

func (g *Gateway) Close() error {
	return g.conn.Close()
}

func (g *Gateway) RequestPosition(ctx context.Context, driverID, tripID string) error {
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()

	const method = pushv1.PushService_SendPush_FullMethodName
	ctx, span := otel.Tracer("tripgo.push").Start(ctx, method, trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()

	headers, _ := metadata.FromOutgoingContext(ctx)
	if headers == nil {
		headers = metadata.MD{}
	}
	otel.GetTextMapPropagator().Inject(ctx, telemetry.Metadata(headers))
	ctx = metadata.NewOutgoingContext(ctx, headers)

	started := time.Now()
	_, err := g.client.SendPush(ctx, &pushv1.SendPushRequest{
		RequestId:   uuid.NewString(),
		RecipientId: driverID,
		Kind:        pushv1.PushKind_PUSH_KIND_REQUEST_POSITION,
		Data:        map[string]string{"trip_id": tripID},
	})
	code := status.Code(err)
	attrs := telemetry.RPCAttributes(method, code)
	g.duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(attrs...))
	span.SetAttributes(attrs...)
	if err != nil {
		span.SetStatus(otelcodes.Error, code.String())
		return fmt.Errorf("запрос координаты в Push Service (%s): %w", code, err)
	}
	return nil
}
