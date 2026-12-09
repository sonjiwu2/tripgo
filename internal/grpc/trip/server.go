package trip

import (
	"log/slog"

	"go.opentelemetry.io/otel/metric"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	tripv1 "github.com/sonjiwu2/tripgo/internal/generated/trip/v1"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/addposition"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/contract"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/createtrip"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/finishtrip"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/gettrip"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/listpositions"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/watch"
)

type base struct {
	tripv1.UnimplementedTripServiceServer
}

type service struct {
	base
	createHandler
	getHandler
	finishHandler
	addHandler
	listHandler
	watchHandler
}

type (
	createHandler = createtrip.Handler
	getHandler    = gettrip.Handler
	finishHandler = finishtrip.Handler
	addHandler    = addposition.Handler
	listHandler   = listpositions.Handler
	watchHandler  = watch.Handler
)

func New(log *slog.Logger, duration metric.Float64Histogram, created contract.Creator, loaded contract.Getter, finished contract.Finisher, saved contract.Saver, waiting contract.Waiting, listed contract.Reader, live *watch.Hub) (*grpc.Server, *health.Server) {
	server := grpc.NewServer(
		grpc.ChainUnaryInterceptor(traceRequest, measure(duration), accessLog(log), recoverRequest(log), mapErrors(log)),
		grpc.ChainStreamInterceptor(traceStream, observeStream(log, duration), recoverStream(log), mapStream(log)),
	)
	tripv1.RegisterTripServiceServer(server, service{
		createHandler: createHandler{Trips: created}, getHandler: getHandler{Trips: loaded},
		finishHandler: finishHandler{Trips: finished}, addHandler: addHandler{Points: saved, Waiting: waiting},
		listHandler: listHandler{Points: listed}, watchHandler: watchHandler{Trips: loaded, Live: live},
	})
	healthServer := health.NewServer()
	healthv1.RegisterHealthServer(server, healthServer)
	healthServer.SetServingStatus(tripv1.TripService_ServiceDesc.ServiceName, healthv1.HealthCheckResponse_SERVING)
	reflection.Register(server)
	return server, healthServer
}
