package push

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelcodes "go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pushv1 "github.com/larkovsasha/course-go/internal/generated/push/v1"
)

type GRPCGateway struct {
	conn     *grpc.ClientConn
	client   pushv1.PushServiceClient
	timeout  time.Duration
	tracer   trace.Tracer
	duration metric.Float64Histogram
}

func NewGRPC(address string, timeout time.Duration, tracer trace.Tracer, meter metric.Meter) (*GRPCGateway, error) {
	duration, err := meter.Float64Histogram("rpc.client.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("create push RPC duration metric: %w", err)
	}
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("create Push Service connection: %w", err)
	}
	return &GRPCGateway{conn: conn, client: pushv1.NewPushServiceClient(conn), timeout: timeout, tracer: tracer, duration: duration}, nil
}

func (g *GRPCGateway) Close() error { return g.conn.Close() }

func (g *GRPCGateway) RequestPosition(ctx context.Context, tripID, driverID uuid.UUID) error {
	method := attribute.String("rpc.method", pushv1.PushService_SendPush_FullMethodName)
	ctx, cancel := context.WithTimeout(ctx, g.timeout)
	defer cancel()
	ctx, span := g.tracer.Start(ctx, "push.request_position", trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(method))
	defer span.End()
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	headers, _ := metadata.FromOutgoingContext(ctx)
	if headers == nil {
		headers = metadata.MD{}
	}
	for key, value := range carrier {
		headers.Set(key, value)
	}
	ctx = metadata.NewOutgoingContext(ctx, headers)
	started := time.Now()
	_, err := g.client.SendPush(ctx, &pushv1.SendPushRequest{
		RequestId: uuid.NewString(), RecipientId: driverID.String(),
		Kind: pushv1.PushKind_PUSH_KIND_REQUEST_POSITION, Data: map[string]string{"trip_id": tripID.String()},
	})
	code := attribute.Int("rpc.grpc.status_code", int(status.Code(err)))
	span.SetAttributes(code)
	g.duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(method, code))
	if err != nil {
		span.SetStatus(otelcodes.Error, status.Code(err).String())
		return fmt.Errorf("send position push: %w", err)
	}
	return nil
}
