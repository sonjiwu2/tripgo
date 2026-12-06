package telemetry

import (
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"google.golang.org/grpc/codes"
)

func RPCAttributes(method string, code codes.Code) []attribute.KeyValue {
	return []attribute.KeyValue{attribute.String("rpc.method", method), attribute.Int("rpc.grpc.status_code", int(code))}
}

func NewRPCHistogram(name string) (metric.Float64Histogram, error) {
	return otel.Meter("github.com/sonjiwu2/tripgo").Float64Histogram(name,
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10),
	)
}
