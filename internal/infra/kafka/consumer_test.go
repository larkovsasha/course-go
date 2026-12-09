package kafka

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/twmb/franz-go/pkg/kgo"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"go.uber.org/mock/gomock"

	"github.com/larkovsasha/course-go/internal/config"
	"github.com/larkovsasha/course-go/internal/consumer/tripcommands"
)

func TestFailedDLQPreservesPositionAndResumesPartition(t *testing.T) {
	control := gomock.NewController(t)
	client := NewMockgroupClient(control)
	handler := NewMockcommandHandler(control)
	dlq := NewMockdeadLetterPublisher(control)
	const topic = "test.commands"
	const dlqTopic = "test.commands.dlq"
	consumed, err := metricnoop.NewMeterProvider().Meter("test").Int64Counter("consumed")
	if err != nil {
		t.Fatal(err)
	}
	c := &Consumer{
		client: client, handler: handler, dlq: dlq,
		settings: config.EventsConfig{CommandsTopic: topic, CommandsDLQTopic: dlqTopic},
		logger:   slog.New(slog.DiscardHandler), tracer: tracenoop.NewTracerProvider().Tracer("test"), consumed: consumed,
	}
	first := &kgo.Record{Topic: topic, Partition: 2, Offset: 9, Value: []byte("valid")}
	bad := &kgo.Record{Topic: topic, Partition: 2, Offset: 10, Value: []byte("broken")}
	last := &kgo.Record{Topic: topic, Partition: 2, Offset: 11, Value: []byte("following")}
	gomock.InOrder(
		handler.EXPECT().Handle(gomock.Any(), first.Value).Return(false, nil),
		handler.EXPECT().Handle(gomock.Any(), bad.Value).Return(false, tripcommands.ErrInvalidJSON),
		dlq.EXPECT().PublishDeadLetter(gomock.Any(), bad, dlqTopic, "invalid_json", tripcommands.ErrInvalidJSON).
			Return(errors.New("DLQ unavailable")),
		client.EXPECT().CommitRecords(gomock.Any(), first).Return(nil),
		client.EXPECT().SetOffsets(map[string]map[int32]kgo.EpochOffset{topic: {2: {Offset: bad.Offset}}}),
		handler.EXPECT().Handle(gomock.Any(), bad.Value).Return(false, tripcommands.ErrInvalidJSON),
		dlq.EXPECT().PublishDeadLetter(gomock.Any(), bad, dlqTopic, "invalid_json", tripcommands.ErrInvalidJSON).Return(nil),
		handler.EXPECT().Handle(gomock.Any(), last.Value).Return(false, nil),
		client.EXPECT().CommitRecords(gomock.Any(), last).Return(nil),
	)
	if c.processBatch(t.Context(), t.Context(), []*kgo.Record{first, bad, last}) {
		t.Fatal("first batch succeeded despite failed DLQ write")
	}
	if !c.processBatch(t.Context(), t.Context(), []*kgo.Record{bad, last}) {
		t.Fatal("partition did not resume after successful DLQ write")
	}
}

func TestShutdownCommitsCurrentCommand(t *testing.T) {
	control := gomock.NewController(t)
	client := NewMockgroupClient(control)
	handler := NewMockcommandHandler(control)
	const topic = "test.commands"
	consumed, err := metricnoop.NewMeterProvider().Meter("test").Int64Counter("consumed")
	if err != nil {
		t.Fatal(err)
	}
	c := &Consumer{
		client: client, handler: handler, settings: config.EventsConfig{CommandsTopic: topic},
		logger: slog.New(slog.DiscardHandler), tracer: tracenoop.NewTracerProvider().Tracer("test"), consumed: consumed,
	}
	readCtx, stopReading := context.WithCancel(t.Context())
	defer stopReading()
	started, release, completed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	current := &kgo.Record{Topic: topic, Offset: 9, Value: []byte("current")}
	next := &kgo.Record{Topic: topic, Offset: 10, Value: []byte("next")}
	gomock.InOrder(
		handler.EXPECT().Handle(gomock.Any(), current.Value).DoAndReturn(func(ctx context.Context, _ []byte) (bool, error) {
			close(started)
			<-release
			return false, ctx.Err()
		}),
		client.EXPECT().CommitRecords(gomock.Any(), current).Return(nil),
		client.EXPECT().SetOffsets(map[string]map[int32]kgo.EpochOffset{topic: {0: {Offset: next.Offset}}}),
	)
	go func() {
		defer close(completed)
		c.processBatch(readCtx, t.Context(), []*kgo.Record{current, next})
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("consumer did not start processing")
	}
	stopReading()
	close(release)
	select {
	case <-completed:
	case <-time.After(3 * time.Second):
		t.Fatal("consumer did not commit on shutdown")
	}
}
