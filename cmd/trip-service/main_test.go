package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"

	"go.opentelemetry.io/otel/metric/noop"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/test/bufconn"

	"github.com/sonjiwu2/tripgo/internal/container"
	tripgrpc "github.com/sonjiwu2/tripgo/internal/grpc/trip"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/watch"
)

func TestStopServersWithHealthWatch(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	listener := bufconn.Listen(1 << 20)
	server, health := tripgrpc.New(slog.New(slog.NewTextHandler(io.Discard, nil)), noop.Float64Histogram{}, nil, nil, nil, nil, nil, nil, watch.New())
	t.Cleanup(server.Stop)
	go func() { _ = server.Serve(listener) }()
	conn, err := grpc.NewClient("passthrough:///test", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	stream, err := healthv1.NewHealthClient(conn).Watch(ctx, &healthv1.HealthCheckRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Recv(); err != nil {
		t.Fatal(err)
	}
	app := &container.App{GRPC: server, Health: health, Server: &http.Server{ReadHeaderTimeout: time.Second}}
	if err := stopServers(ctx, app); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := stream.Recv(); err != nil {
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			break
		}
	}
}
