package trip

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
)

type Health struct {
	*health.Server
	ctx  context.Context
	stop context.CancelFunc
}

func newHealth() *Health {
	ctx, stop := context.WithCancel(context.Background())
	return &Health{Server: health.NewServer(), ctx: ctx, stop: stop}
}

func (h *Health) Watch(req *healthv1.HealthCheckRequest, stream grpc.ServerStreamingServer[healthv1.HealthCheckResponse]) error {
	ctx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	stop := context.AfterFunc(h.ctx, cancel)
	defer stop()
	return h.Server.Watch(req, healthStream{ServerStreamingServer: stream, ctx: ctx})
}

func (h *Health) Shutdown() {
	h.Server.Shutdown()
	h.stop()
}

type healthStream struct {
	grpc.ServerStreamingServer[healthv1.HealthCheckResponse]
	ctx context.Context
}

func (s healthStream) Context() context.Context {
	return s.ctx
}
