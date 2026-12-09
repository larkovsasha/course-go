package kafka

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/larkovsasha/course-go/internal/domain/trip"
)

const operationTimeout = 2 * time.Second

const completedEventType = "trip.completed"

var destination = attribute.Key("messaging.destination.name")

type Producer struct {
	client    *kgo.Client
	topic     string
	tracer    trace.Tracer
	duration  metric.Float64Histogram
	published metric.Int64Counter
}

func NewProducer(brokers []string, topic string, tracer trace.Tracer, meter metric.Meter) (*Producer, error) {
	duration, err := meter.Float64Histogram("messaging.publish.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, fmt.Errorf("create Kafka publish duration metric: %w", err)
	}
	published, err := meter.Int64Counter("tripgo.events.published")
	if err != nil {
		return nil, fmt.Errorf("create completed events metric: %w", err)
	}
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.RecordDeliveryTimeout(operationTimeout), kgo.MaxBufferedRecords(256))
	if err != nil {
		return nil, fmt.Errorf("create Kafka producer: %w", err)
	}
	return &Producer{client: client, topic: topic, tracer: tracer, duration: duration, published: published}, nil
}

func (p *Producer) Close() { p.client.Close() }

func (p *Producer) PublishTripCompleted(ctx context.Context, value trip.Trip) error {
	record, err := completedRecord(p.topic, value, time.Now())
	if err == nil {
		err = p.publish(ctx, record, true)
	}
	result := "ok"
	if err != nil {
		result = "error"
	}
	p.published.Add(ctx, 1, metric.WithAttributes(attribute.String("event_type", completedEventType), attribute.String("result", result)))
	return err
}

func completedRecord(topic string, value trip.Trip, now time.Time) (*kgo.Record, error) {
	if value.FinishedAt == nil {
		return nil, errors.New("completed trip is missing finished_at")
	}
	event := completedEvent{
		ID: uuid.New(), Type: completedEventType, TripID: value.ID, UserID: value.UserID, DriverID: value.DriverID,
		Price: value.Price, StartedAt: value.StartedAt.UTC(), FinishedAt: value.FinishedAt.UTC(), OccurredAt: now.UTC(),
	}
	body, err := json.Marshal(event)
	if err != nil {
		return nil, fmt.Errorf("encode completed trip event: %w", err)
	}
	return &kgo.Record{
		Topic: topic, Key: []byte(value.ID.String()), Value: body,
		Headers: []kgo.RecordHeader{
			{Key: "event_type", Value: []byte(event.Type)},
			{Key: "event_id", Value: []byte(event.ID.String())},
			{Key: "content-type", Value: []byte("application/json")},
		},
	}, nil
}

type completedEvent struct {
	ID         uuid.UUID `json:"event_id"`
	Type       string    `json:"event_type"`
	TripID     uuid.UUID `json:"trip_id"`
	UserID     uuid.UUID `json:"user_id"`
	DriverID   uuid.UUID `json:"driver_id"`
	Price      int64     `json:"price"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	OccurredAt time.Time `json:"occurred_at"`
}

func (p *Producer) PublishDeadLetter(ctx context.Context, source *kgo.Record, topic, reason string, cause error) error {
	record := deadLetterRecord(source, topic, reason, cause, time.Now())
	return p.publish(ctx, record, false)
}

func deadLetterRecord(source *kgo.Record, topic, reason string, cause error, now time.Time) *kgo.Record {
	return &kgo.Record{
		Topic: topic, Key: source.Key, Value: source.Value,
		Headers: append(slices.Clone(source.Headers),
			kgo.RecordHeader{Key: "dlq.reason", Value: []byte(reason)},
			kgo.RecordHeader{Key: "dlq.error", Value: []byte(cause.Error())},
			kgo.RecordHeader{Key: "dlq.original_topic", Value: []byte(source.Topic)},
			kgo.RecordHeader{Key: "dlq.original_partition", Value: strconv.AppendInt(nil, int64(source.Partition), 10)},
			kgo.RecordHeader{Key: "dlq.original_offset", Value: strconv.AppendInt(nil, source.Offset, 10)},
			kgo.RecordHeader{Key: "dlq.occurred_at", Value: []byte(now.UTC().Format(time.RFC3339Nano))},
		),
	}
}

func (p *Producer) publish(ctx context.Context, record *kgo.Record, injectTrace bool) (err error) {
	ctx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	topic := destination.String(record.Topic)
	ctx, span := p.tracer.Start(ctx, "publish", trace.WithSpanKind(trace.SpanKindProducer), trace.WithAttributes(topic))
	defer span.End()
	if injectTrace {
		otel.GetTextMapPropagator().Inject(ctx, recordCarrier{record: record})
	}
	started := time.Now()
	defer func() {
		p.duration.Record(ctx, time.Since(started).Seconds(), metric.WithAttributes(topic))
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "publish failed")
		}
	}()
	done := make(chan error, 1)
	p.client.Produce(ctx, record, func(_ *kgo.Record, err error) { done <- err })
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

type recordCarrier struct{ record *kgo.Record }

func (c recordCarrier) Get(key string) string {
	for _, header := range c.record.Headers {
		if header.Key == key {
			return string(header.Value)
		}
	}
	return ""
}

func (c recordCarrier) Set(key, value string) {
	c.record.Headers = append(c.record.Headers, kgo.RecordHeader{Key: key, Value: []byte(value)})
}

func (c recordCarrier) Keys() []string {
	keys := make([]string, 0, len(c.record.Headers))
	for _, header := range c.record.Headers {
		keys = append(keys, header.Key)
	}
	return keys
}
