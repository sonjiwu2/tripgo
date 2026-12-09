package container

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"

	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"

	"github.com/sonjiwu2/tripgo/internal/config"
	"github.com/sonjiwu2/tripgo/internal/consumer/tripcommands"
	"github.com/sonjiwu2/tripgo/internal/gateway/push"
	tripgrpc "github.com/sonjiwu2/tripgo/internal/grpc/trip"
	"github.com/sonjiwu2/tripgo/internal/grpc/trip/watch"
	poslist "github.com/sonjiwu2/tripgo/internal/http/position/list"
	possave "github.com/sonjiwu2/tripgo/internal/http/position/save"
	"github.com/sonjiwu2/tripgo/internal/http/probe"
	"github.com/sonjiwu2/tripgo/internal/http/router"
	triphttp "github.com/sonjiwu2/tripgo/internal/http/trip/create"
	finishhttp "github.com/sonjiwu2/tripgo/internal/http/trip/finish"
	gethttp "github.com/sonjiwu2/tripgo/internal/http/trip/get"
	"github.com/sonjiwu2/tripgo/internal/infra/kafka"
	"github.com/sonjiwu2/tripgo/internal/infra/postgres"
	"github.com/sonjiwu2/tripgo/internal/infra/postgres/transaction"
	"github.com/sonjiwu2/tripgo/internal/infra/telemetry"
	positionrepo "github.com/sonjiwu2/tripgo/internal/repository/position"
	triprepo "github.com/sonjiwu2/tripgo/internal/repository/trip"
	poslistuc "github.com/sonjiwu2/tripgo/internal/usecase/position/list"
	possaveuc "github.com/sonjiwu2/tripgo/internal/usecase/position/save"
	tripcreate "github.com/sonjiwu2/tripgo/internal/usecase/trip/create"
	tripfinish "github.com/sonjiwu2/tripgo/internal/usecase/trip/finish"
	tripget "github.com/sonjiwu2/tripgo/internal/usecase/trip/get"
	"github.com/sonjiwu2/tripgo/internal/worker/positions"
)

type App struct {
	Server       *http.Server
	GRPC         *grpc.Server
	Health       *health.Server
	Log          *slog.Logger
	positions    *positions.Pool
	live         *watch.Hub
	stopConsumer context.CancelFunc
	consumerDone <-chan struct{}

	once  sync.Once
	err   error
	close func(context.Context) error
}

func New(ctx, work context.Context, cfg config.Config) (*App, error) {
	log := telemetry.NewLogger(cfg.Log.Level, cfg.OTEL.ServiceName)
	shutdown, err := telemetry.Setup(ctx, cfg.OTEL)
	if err != nil {
		log.Error("телеметрия не поднялась, продолжаю без неё", "err", err)
		shutdown = func(context.Context) error { return nil }
	}

	meters, err := telemetry.NewMeters()
	if err != nil {
		_ = shutdown(ctx)
		return nil, err
	}

	rpcDuration, err := telemetry.NewRPCHistogram("rpc.server.duration")
	if err != nil {
		_ = shutdown(ctx)
		return nil, err
	}

	pushDuration, err := telemetry.NewRPCHistogram("rpc.client.duration")
	if err != nil {
		_ = shutdown(ctx)
		return nil, err
	}

	pool, err := postgres.NewPool(ctx, cfg.DB)
	if err != nil {
		_ = shutdown(ctx)
		return nil, err
	}

	live := watch.New()
	repo := triprepo.New(pool, cfg.DB.QueryTimeout)
	if err = telemetry.WatchActive(log, repo); err != nil {
		log.Error("счётчик активных поездок не включился", "err", err)
	}
	points := positionrepo.New(pool, cfg.DB.QueryTimeout)

	tx := transaction.NewTxManager(pool, cfg.DB.QueryTimeout)
	created := tripcreate.New(repo, tx, log, meters.Created)
	finish := tripfinish.New(repo, tx, log, meters.Completed)
	loaded := tripget.New(repo)
	saved := watch.Notify(possaveuc.New(points, tx, meters.PositionsSaved), live)
	listed := poslistuc.New(points, repo)
	gateway, err := push.New(cfg.Push.Addr, cfg.Push.Timeout, pushDuration)
	if err != nil {
		pool.Close()
		_ = shutdown(ctx)
		return nil, err
	}
	broker, err := kgo.NewClient(
		kgo.SeedBrokers(cfg.Kafka.Brokers...),
		kgo.RecordDeliveryTimeout(cfg.Kafka.Timeout),
		kgo.MaxBufferedRecords(128),
	)
	if err != nil {
		_ = gateway.Close()
		pool.Close()
		_ = shutdown(ctx)
		return nil, err
	}
	producer, err := kafka.NewProducer(broker, log, cfg.Kafka.EventsTopic, cfg.Kafka.Timeout)
	if err != nil {
		broker.Close()
		_ = gateway.Close()
		pool.Close()
		_ = shutdown(ctx)
		return nil, err
	}
	commands := tripcreate.ForCommands(created, repo)
	commandHandler, err := tripcommands.NewHandler(commands, producer, log, cfg.Kafka.DLQTopic)
	if err != nil {
		broker.Close()
		_ = gateway.Close()
		pool.Close()
		_ = shutdown(ctx)
		return nil, err
	}
	if err := kafka.WatchLag(broker, cfg.Kafka.Group, cfg.Kafka.CommandsTopic, cfg.Kafka.Timeout); err != nil {
		log.Error("метрика consumer lag не включилась", "err", err)
	}
	consumer := kafka.NewConsumer(cfg.Kafka.Brokers, cfg.Kafka.Group, cfg.Kafka.CommandsTopic, cfg.Kafka.Timeout, commandHandler, log)
	consumerCtx, stopConsumer := context.WithCancel(work)
	consumerDone := make(chan struct{})
	go func() {
		defer close(consumerDone)
		consumer.Run(consumerCtx)
	}()

	finished := watch.AfterFinish(tripfinish.PublishAfterFinish(finish, producer), live)

	poller := positions.New(log, points, gateway, positions.Config{
		Interval:    cfg.Position.CheckInterval,
		Stale:       cfg.Position.StaleAfter,
		Workers:     cfg.Position.Workers,
		Queue:       cfg.Position.QueueSize,
		BatchSize:   cfg.Position.ScanBatchSize,
		PushTimeout: cfg.Push.Timeout,
	}, meters.StaleChecks, meters.PositionRequests, meters.PositionDuration, meters.RowsRead)
	if err = telemetry.WatchPositions(poller); err != nil {
		log.Error("метрики опроса координат не включились", "err", err)
	}
	poller.Start(work)
	handler := router.New(
		triphttp.NewHandler(created, log),
		gethttp.NewHandler(loaded, log),
		finishhttp.NewHandler(finished, log),
		possave.NewHandler(saved, poller, log),
		poslist.NewHandler(listed, log),
		probe.New(pool, cfg.DB.QueryTimeout),
	)

	grpcServer, healthServer := tripgrpc.New(log, rpcDuration, created, loaded, finished, saved, poller, listed, live)

	return &App{
		stopConsumer: stopConsumer,
		consumerDone: consumerDone,
		live:         live,
		GRPC:         grpcServer,
		Health:       healthServer,
		Log:          log,
		positions:    poller,
		Server: &http.Server{
			Addr:              cfg.HTTP.Addr,
			Handler:           router.Routes(handler, log, meters.HTTPDuration, meters.HTTPActive),
			ReadTimeout:       cfg.HTTP.ReadTimeout,
			ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout,
			WriteTimeout:      cfg.HTTP.WriteTimeout,
			IdleTimeout:       cfg.HTTP.IdleTimeout,
		},
		close: func(ctx context.Context) error {
			err := errors.Join(shutdown(ctx), gateway.Close())
			broker.Close()
			pool.Close()
			return err
		},
	}, nil
}

func (a *App) DropStreams() {
	if a.live != nil {
		a.live.Close()
	}
}

func (a *App) Stop(ctx context.Context) error {
	a.stopConsumer()
	err := a.positions.Stop(ctx)
	select {
	case <-a.consumerDone:
		return err
	case <-ctx.Done():
		return errors.Join(err, ctx.Err())
	}
}

func (a *App) Close(ctx context.Context) error {
	a.once.Do(func() {
		if a.close != nil {
			a.err = a.close(ctx)
		}
	})
	return a.err
}
