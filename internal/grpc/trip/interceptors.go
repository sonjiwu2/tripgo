package trip

import (
	"context"
	"errors"
	"log/slog"
	"runtime/debug"
	"time"

	"go.opentelemetry.io/otel"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	domaintrip "github.com/sonjiwu2/tripgo/internal/domain/trip"
	"github.com/sonjiwu2/tripgo/internal/infra/telemetry"
)

func traceRequest(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
	incoming, _ := metadata.FromIncomingContext(ctx)
	ctx = otel.GetTextMapPropagator().Extract(ctx, telemetry.Metadata(incoming))
	ctx, span := otel.Tracer("tripgo.grpc").Start(ctx, info.FullMethod, trace.WithSpanKind(trace.SpanKindServer))
	defer span.End()
	out, err := next(ctx, req)
	span.SetAttributes(telemetry.RPCAttributes(info.FullMethod, status.Code(err))...)
	if err != nil {
		span.SetStatus(otelcodes.Error, status.Code(err).String())
	}
	return out, err
}

func measure(hist metric.Float64Histogram) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		started := time.Now()
		out, err := next(ctx, req)
		hist.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(telemetry.RPCAttributes(info.FullMethod, status.Code(err))...))
		return out, err
	}
}

func accessLog(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		started := time.Now()
		out, err := next(ctx, req)
		log.InfoContext(ctx, "gRPC запрос", "method", info.FullMethod, "code", status.Code(err).String(), "elapsed", time.Since(started))
		return out, err
	}
}

func recoverRequest(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (_ any, err error) {
		defer func() {
			if p := recover(); p != nil {
				log.ErrorContext(ctx, "паника в gRPC", "method", info.FullMethod, "panic", p, "stack", string(debug.Stack()))
				err = status.Error(codes.Internal, "внутренняя ошибка")
			}
		}()
		return next(ctx, req)
	}
}

func mapErrors(log *slog.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		out, err := next(ctx, req)
		if err == nil {
			return out, nil
		}
		var field *domaintrip.FieldError
		switch {
		case errors.As(err, &field):
			return nil, status.Error(codes.InvalidArgument, field.Error())
		case errors.Is(err, domaintrip.ErrTripNotFound):
			return nil, status.Error(codes.NotFound, domaintrip.ErrTripNotFound.Error())
		case errors.Is(err, domaintrip.ErrTripCompleted):
			return nil, status.Error(codes.FailedPrecondition, domaintrip.ErrTripCompleted.Error())
		case errors.Is(err, domaintrip.ErrDriverBusy):
			return nil, status.Error(codes.AlreadyExists, domaintrip.ErrDriverBusy.Error())
		default:
			if _, ok := status.FromError(err); ok {
				return nil, err
			}
			log.ErrorContext(ctx, "gRPC запрос не обработан", "err", err)
			return nil, status.Error(codes.Internal, "внутренняя ошибка")
		}
	}
}
