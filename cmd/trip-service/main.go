package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/sonjiwu2/tripgo/internal/config"
	"github.com/sonjiwu2/tripgo/internal/container"
	"github.com/sonjiwu2/tripgo/internal/infra/telemetry"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		telemetry.NewLogger(slog.LevelError, "trip-service").Error("конфиг не прочитан", "err", err)
		os.Exit(1)
	}

	os.Exit(run(cfg))
}

func run(cfg config.Config) int {
	log := telemetry.NewLogger(cfg.Log.Level, cfg.OTEL.ServiceName)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	work, stopWork := context.WithCancel(context.Background())
	defer stopWork()

	var listenerConfig net.ListenConfig
	grpcListener, err := listenerConfig.Listen(ctx, "tcp", cfg.GRPCAddr)
	if err != nil {
		log.ErrorContext(ctx, "не удалось открыть порт gRPC", "err", err)
		return 1
	}
	defer grpcListener.Close()

	app, err := container.New(ctx, work, cfg)
	if err != nil {
		log.ErrorContext(ctx, "не удалось собрать сервис", "err", err)
		return 1
	}

	listenErr := make(chan error, 2)
	go func() {
		app.Log.Info("сервер запущен", "addr", cfg.HTTP.Addr)
		listenErr <- app.Server.ListenAndServe()
	}()

	go func() {
		app.Log.Info("gRPC сервер запущен", "addr", cfg.GRPCAddr)
		listenErr <- app.GRPC.Serve(grpcListener)
	}()

	var serverErr error
	select {
	case <-ctx.Done():
	case serverErr = <-listenErr:
	}

	stop()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.HTTP.ShutdownTimeout)
	defer cancel()
	watchdog := time.AfterFunc(cfg.HTTP.ShutdownTimeout, func() {
		app.Log.Error("не уложились в SHUTDOWN_TIMEOUT, завершаю процесс")
		os.Exit(1)
	})
	defer watchdog.Stop()

	exitCode := 0
	if serverErr != nil && !errors.Is(serverErr, http.ErrServerClosed) {
		app.Log.Error("сервер завершился с ошибкой", "err", serverErr)
		exitCode = 1
	}

	app.Log.Info("сервер останавливается")
	if err := stopServers(shutdownCtx, app); err != nil {
		app.Log.Error("не уложились в SHUTDOWN_TIMEOUT, обрываю соединения", "err", err)
		exitCode = 1
	}
	if err := app.Stop(shutdownCtx); err != nil {
		app.Log.Error("фоновые задачи не успели остановиться", "err", err)
		exitCode = 1
	}
	if err := app.Close(shutdownCtx); err != nil {
		app.Log.Error("не получилось закрыть сервис", "err", err)
		exitCode = 1
	}
	app.Log.Info("сервис остановлен")
	return exitCode
}

func stopServers(ctx context.Context, app *container.App) error {
	app.DropStreams()
	app.Health.Shutdown()
	grpcDone := make(chan struct{})
	go func() {
		app.GRPC.GracefulStop()
		close(grpcDone)
	}()

	if err := app.Server.Shutdown(ctx); err != nil {
		_ = app.Server.Close()
		app.GRPC.Stop()
		return err
	}
	select {
	case <-grpcDone:
		return nil
	case <-ctx.Done():
		app.GRPC.Stop()
		return ctx.Err()
	}
}
