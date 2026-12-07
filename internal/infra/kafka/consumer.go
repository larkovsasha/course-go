//go:generate go tool mockgen -source ${GOFILE} -destination mocks_test.go -package ${GOPACKAGE}

package kafka

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/larkovsasha/course-go/internal/config"
	"github.com/larkovsasha/course-go/internal/consumer/tripcommands"
	"github.com/larkovsasha/course-go/internal/domain/trip"
)

const (
	batchSize        = 8
	partitionWorkers = 4
)

type commandHandler interface {
	Handle(ctx context.Context, data []byte) (bool, error)
}

type deadLetterPublisher interface {
	PublishDeadLetter(ctx context.Context, source *kgo.Record, topic, reason string, cause error) error
}

type groupClient interface {
	PollRecords(ctx context.Context, maxRecords int) kgo.Fetches
	CommitRecords(ctx context.Context, rs ...*kgo.Record) error
	SetOffsets(map[string]map[int32]kgo.EpochOffset)
	AllowRebalance()
	Close()
}

type Consumer struct {
	client   groupClient
	admin    *kadm.Client
	settings config.EventsConfig
	handler  commandHandler
	dlq      deadLetterPublisher
	logger   *slog.Logger
	tracer   trace.Tracer
	consumed metric.Int64Counter
	lag      metric.Int64Gauge
}

func NewConsumer(settings config.EventsConfig, handler commandHandler, producer *Producer, logger *slog.Logger,
	tracer trace.Tracer, meter metric.Meter,
) (*Consumer, error) {
	consumed, err := meter.Int64Counter("tripgo.commands.consumed")
	if err != nil {
		return nil, fmt.Errorf("create Kafka commands metric: %w", err)
	}
	lag, err := meter.Int64Gauge("tripgo.consumer.lag")
	if err != nil {
		return nil, fmt.Errorf("create Kafka lag metric: %w", err)
	}
	client, err := kgo.NewClient(
		kgo.SeedBrokers(settings.Brokers...), kgo.ConsumerGroup(settings.ConsumerGroup), kgo.ConsumeTopics(settings.CommandsTopic),
		kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()), kgo.DisableAutoCommit(), kgo.BlockRebalanceOnPoll(),
	)
	if err != nil {
		return nil, fmt.Errorf("create Kafka commands consumer: %w", err)
	}
	return &Consumer{
		client: client, admin: kadm.NewClient(producer.client), settings: settings, handler: handler, dlq: producer,
		logger: logger, tracer: tracer, consumed: consumed, lag: lag,
	}, nil
}

func (c *Consumer) Close() { c.client.Close() }

func (c *Consumer) Run(readCtx, workCtx context.Context) {
	var workers sync.WaitGroup
	workers.Go(func() { c.observeLag(readCtx) })
	defer workers.Wait()
	for readCtx.Err() == nil {
		fetches := c.client.PollRecords(readCtx, batchSize)
		retry := false
		fetches.EachError(func(topic string, partition int32, err error) {
			if readCtx.Err() == nil {
				c.logger.WarnContext(readCtx, "fetch trip commands", "topic", topic, "partition", partition, "error", err)
				retry = true
			}
		})
		if !c.processBatch(readCtx, workCtx, fetches.Records()) {
			retry = true
		}
		c.client.AllowRebalance()
		if retry {
			timer := time.NewTimer(250 * time.Millisecond)
			select {
			case <-timer.C:
			case <-readCtx.Done():
				timer.Stop()
			}
		}
	}
}

type partitionBatch struct {
	records []*kgo.Record
	last    *kgo.Record
	rewind  *kgo.Record
}

func (c *Consumer) processBatch(readCtx, workCtx context.Context, records []*kgo.Record) bool {
	if len(records) == 0 {
		return true
	}
	partitions := make(map[int32]*partitionBatch)
	for _, record := range records {
		partition := partitions[record.Partition]
		if partition == nil {
			partition = &partitionBatch{}
			partitions[record.Partition] = partition
		}
		partition.records = append(partition.records, record)
	}
	jobs := make(chan *partitionBatch, len(partitions))
	for _, partition := range partitions {
		slices.SortStableFunc(partition.records, compareOffsets)
		jobs <- partition
	}
	close(jobs)
	var workers sync.WaitGroup
	for range min(partitionWorkers, len(partitions)) {
		workers.Go(func() {
			for partition := range jobs {
				c.processPartition(readCtx, workCtx, partition)
			}
		})
	}
	workers.Wait()
	return c.commitBatch(workCtx, partitions)
}

func compareOffsets(left, right *kgo.Record) int {
	return cmp.Compare(left.Offset, right.Offset)
}

func (c *Consumer) processPartition(readCtx, workCtx context.Context, partition *partitionBatch) {
	for _, record := range partition.records {
		if readCtx.Err() != nil || workCtx.Err() != nil || !c.handleRecord(workCtx, record) {
			partition.rewind = record
			return
		}
		partition.last = record
	}
}

func (c *Consumer) commitBatch(ctx context.Context, partitions map[int32]*partitionBatch) bool {
	last := make([]*kgo.Record, 0, len(partitions))
	for _, partition := range partitions {
		if partition.last != nil {
			last = append(last, partition.last)
		}
	}
	var commitErr error
	if len(last) > 0 {
		commitCtx, cancel := context.WithTimeout(ctx, operationTimeout)
		commitErr = c.client.CommitRecords(commitCtx, last...)
		cancel()
		if commitErr != nil {
			c.logger.WarnContext(ctx, "commit trip command offsets", "error", commitErr)
		}
	}
	// Kafka fetch positions run ahead of commits. Seek back if a record or its commit failed.
	rewind := make(map[int32]kgo.EpochOffset)
	for key, partition := range partitions {
		record := partition.rewind
		if commitErr != nil {
			record = partition.records[0]
		}
		if record != nil {
			rewind[key] = kgo.EpochOffset{Epoch: record.LeaderEpoch, Offset: record.Offset}
		}
	}
	if len(rewind) > 0 {
		c.client.SetOffsets(map[string]map[int32]kgo.EpochOffset{c.settings.CommandsTopic: rewind})
		return false
	}
	return true
}

func (c *Consumer) handleRecord(ctx context.Context, record *kgo.Record) bool {
	ctx = otel.GetTextMapPropagator().Extract(ctx, recordCarrier{record: record})
	ctx, span := c.tracer.Start(ctx, "consume", trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(destination.String(record.Topic)))
	defer span.End()
	commandCtx, cancel := context.WithTimeout(ctx, operationTimeout)
	duplicate, err := c.handler.Handle(commandCtx, record.Value)
	cancel()
	if err == nil {
		result := "ok"
		if duplicate {
			result = "duplicate"
		}
		c.consumed.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
		return true
	}
	if ctx.Err() != nil {
		return false
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, "command failed")
	reason := deadLetterReason(err)
	if publishErr := c.dlq.PublishDeadLetter(ctx, record, c.settings.CommandsDLQTopic, reason, err); publishErr != nil {
		c.logger.ErrorContext(ctx, "publish trip command to DLQ", "partition", record.Partition, "offset", record.Offset,
			"reason", reason, "error", publishErr)
		return false
	}
	c.logger.ErrorContext(ctx, "trip command moved to DLQ", "topic", record.Topic, "partition", record.Partition,
		"offset", record.Offset, "reason", reason, "error", err)
	c.consumed.Add(ctx, 1, metric.WithAttributes(attribute.String("result", "dlq")))
	return true
}

func deadLetterReason(err error) string {
	var validation trip.ValidationError
	switch {
	case errors.Is(err, tripcommands.ErrInvalidJSON):
		return "invalid_json"
	case errors.As(err, &validation):
		return "validation"
	case errors.Is(err, trip.ErrDriverBusy):
		return "driver_busy"
	default:
		return "processing_error"
	}
}

func (c *Consumer) observeLag(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			c.collectLag(ctx)
		case <-ctx.Done():
			return
		}
	}
}

func (c *Consumer) collectLag(ctx context.Context) {
	queryCtx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	groups, err := c.admin.Lag(queryCtx, c.settings.ConsumerGroup)
	group, ok := groups[c.settings.ConsumerGroup]
	if err != nil || !ok || group.Error() != nil {
		return
	}
	partitions := group.Lag[c.settings.CommandsTopic]
	if len(partitions) == 0 {
		return
	}
	var total int64
	for _, partition := range partitions {
		if partition.Err != nil || partition.Lag < 0 {
			return
		}
		total += partition.Lag
	}
	c.lag.Record(ctx, total)
}
