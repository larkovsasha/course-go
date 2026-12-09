package grpcserver

import (
	"context"
	"fmt"
	"log/slog"
	"runtime/debug"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health"
	healthv1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"

	tripv1 "github.com/larkovsasha/course-go/internal/generated/trip/v1"
)

type middleware struct {
	logger   *slog.Logger
	tracer   trace.Tracer
	duration metric.Float64Histogram
}

func New(service tripv1.TripServiceServer, logger *slog.Logger, tracer trace.Tracer, meter metric.Meter) (*grpc.Server, error) {
	duration, err := meter.Float64Histogram("rpc.server.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("create gRPC server duration metric: %w", err)
	}
	m := middleware{logger: logger, tracer: tracer, duration: duration}
	server := grpc.NewServer(grpc.UnaryInterceptor(m.unary), grpc.StreamInterceptor(m.stream))
	tripv1.RegisterTripServiceServer(server, service)
	serviceHealth := health.NewServer()
	serviceHealth.SetServingStatus(tripv1.TripService_ServiceDesc.ServiceName, healthv1.HealthCheckResponse_SERVING)
	healthv1.RegisterHealthServer(server, serviceHealth)
	reflection.Register(server)
	return server, nil
}

func (m middleware) unary(ctx context.Context, request any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
	var response any
	err := m.observe(ctx, info.FullMethod, func(ctx context.Context) error {
		var err error
		response, err = next(ctx, request)
		return err
	})
	return response, err
}

func (m middleware) stream(service any, stream grpc.ServerStream, info *grpc.StreamServerInfo, next grpc.StreamHandler) error {
	return m.observe(stream.Context(), info.FullMethod, func(ctx context.Context) error {
		return next(service, serverStream{ServerStream: stream, ctx: ctx})
	})
}

type serverStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s serverStream) Context() context.Context { return s.ctx }

func (m middleware) observe(ctx context.Context, method string, next func(context.Context) error) (err error) {
	if headers, ok := metadata.FromIncomingContext(ctx); ok {
		ctx = otel.GetTextMapPropagator().Extract(ctx, metadataCarrier(headers))
	}
	methodAttr := attribute.String("rpc.method", method)
	ctx, span := m.tracer.Start(ctx, method, trace.WithSpanKind(trace.SpanKindServer), trace.WithAttributes(methodAttr))
	defer span.End()
	startedAt := time.Now()
	defer func() {
		if panicValue := recover(); panicValue != nil {
			m.logger.ErrorContext(ctx, "gRPC request panicked", "method", method,
				"panic", panicValue, "stack", string(debug.Stack()))
			err = status.Error(codes.Internal, "internal error")
		}
		code := status.Code(err)
		codeAttr := attribute.Int("rpc.grpc.status_code", int(code))
		span.SetAttributes(codeAttr)
		if code != codes.OK {
			span.SetStatus(otelcodes.Error, code.String())
		}
		duration := time.Since(startedAt)
		m.duration.Record(ctx, duration.Seconds(), metric.WithAttributes(methodAttr, codeAttr))
		m.logger.InfoContext(ctx, "gRPC request", "method", method,
			"code", code.String(), "duration_ms", float64(duration)/float64(time.Millisecond))
	}()
	return next(ctx)
}

type metadataCarrier metadata.MD

func (c metadataCarrier) Get(key string) string {
	if values := metadata.MD(c).Get(key); len(values) > 0 {
		return values[0]
	}
	return ""
}

func (c metadataCarrier) Set(key, value string) { metadata.MD(c).Set(key, value) }

func (c metadataCarrier) Keys() []string {
	keys := make([]string, 0, len(c))
	for key := range c {
		keys = append(keys, key)
	}
	return keys
}
