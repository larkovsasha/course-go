//go:build integration

package kafka

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kadm"
	"github.com/twmb/franz-go/pkg/kgo"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/larkovsasha/course-go/internal/config"
	"github.com/larkovsasha/course-go/internal/consumer/tripcommands"
	"github.com/larkovsasha/course-go/internal/domain/trip"
	"github.com/larkovsasha/course-go/internal/infra/postgres/transaction"
	"github.com/larkovsasha/course-go/internal/infra/telemetry"
	triprepository "github.com/larkovsasha/course-go/internal/repository/trip"
	"github.com/larkovsasha/course-go/internal/usecase/trip/create"
	"github.com/larkovsasha/course-go/internal/usecase/trip/finish"
)

func TestTripKafkaFlow(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	settings, broker, admin := setupBroker(t, ctx)
	db := setupDatabase(t, ctx)
	timeout := 3 * time.Second
	repo := triprepository.NewRepository(db, timeout)
	history := triprepository.NewHistoryRepository(db, timeout)
	manager := transaction.NewManager(db, timeout)
	logger := slog.New(slog.DiscardHandler)
	meterProvider := metricnoop.NewMeterProvider()
	tracer := tracenoop.NewTracerProvider().Tracer("test")
	meter := meterProvider.Meter("test")
	metrics, err := telemetry.NewTripMetrics(meterProvider, repo)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = metrics.Close() })
	creator := create.New(repo, history, nil, manager, metrics, logger, time.Hour)
	inbox := triprepository.NewCommandInbox(db, timeout)
	handler := tripcommands.New(create.NewCommand(creator, inbox))
	producer, err := NewProducer(settings.Brokers, settings.TripEventsTopic, tracer, meter)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(producer.Close)
	consumer, err := NewConsumer(settings, handler, producer, logger, tracer, meter)
	if err != nil {
		t.Fatal(err)
	}
	readCtx, stopReading := context.WithCancel(t.Context())
	workCtx, stopWorkers := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		consumer.Run(readCtx, workCtx)
	}()
	t.Cleanup(func() {
		stopReading()
		defer stopWorkers()
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			stopWorkers()
			t.Error("Kafka consumer did not drain before deadline")
			<-stopped
		}
		consumer.Close()
	})

	firstID, followingID, conflictingID := uuid.New(), uuid.New(), uuid.New()
	firstDriver, followingDriver := uuid.New(), uuid.New()
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := db.Exec(cleanup, "DELETE FROM trips WHERE driver_id IN ($1, $2)", firstDriver, followingDriver); err != nil {
			t.Errorf("delete integration trip fixtures: %v", err)
		}
	})
	first := commandPayload(t, firstID, firstDriver)
	conflict := commandPayload(t, conflictingID, firstDriver)
	following := commandPayload(t, followingID, followingDriver)
	broken := []byte("{bad json")
	records := []*kgo.Record{
		{Topic: settings.CommandsTopic, Key: []byte(firstDriver.String()), Value: first},
		{Topic: settings.CommandsTopic, Key: []byte(firstDriver.String()), Value: first},
		{
			Topic: settings.CommandsTopic, Key: []byte(firstDriver.String()), Value: broken,
			Headers: []kgo.RecordHeader{{Key: "content-type", Value: []byte("application/json")}},
		},
		{Topic: settings.CommandsTopic, Key: []byte(firstDriver.String()), Value: conflict},
		{Topic: settings.CommandsTopic, Key: []byte(followingDriver.String()), Value: following},
	}
	if err := broker.ProduceSync(ctx, records...).FirstErr(); err != nil {
		t.Fatalf("publish integration commands: %v", err)
	}
	waitForCommit(t, ctx, admin, settings, records[len(records)-1].Offset+1)
	var tripID uuid.UUID
	if err := db.QueryRow(ctx, "SELECT trip_id FROM processed_commands WHERE command_id = $1", firstID).Scan(&tripID); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow(ctx, "SELECT COUNT(*) FROM trips WHERE driver_id = $1", firstDriver).Scan(&count); err != nil || count != 1 {
		t.Fatalf("trip count after duplicate delivery = %d, %v", count, err)
	}
	if err := db.QueryRow(ctx, "SELECT COUNT(*) FROM processed_commands WHERE command_id = $1", followingID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("processed commands after a broken record = %d, %v", count, err)
	}
	if err := db.QueryRow(ctx, "SELECT COUNT(*) FROM processed_commands WHERE command_id = $1", conflictingID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("conflicting inbox count = %d, %v", count, err)
	}
	dead := readRecords(t, ctx, settings.Brokers, settings.CommandsDLQTopic, 2)
	assertDeadLetter(t, dead[0], records[2], "invalid_json")
	assertDeadLetter(t, dead[1], records[3], "driver_busy")

	finisher := finish.New(repo, history, manager, metrics, logger, producer)
	finished, err := finisher.Execute(ctx, tripID)
	if err != nil || finished.Status != trip.Completed {
		t.Fatalf("finish trip = %+v, %v", finished, err)
	}
	events := readRecords(t, ctx, settings.Brokers, settings.TripEventsTopic, 1)
	var event completedEvent
	if err := json.Unmarshal(events[0].Value, &event); err != nil {
		t.Fatal(err)
	}
	headers := recordCarrier{record: events[0]}
	if event.TripID != tripID || string(events[0].Key) != tripID.String() || headers.Get("event_type") != completedEventType ||
		headers.Get("event_id") != event.ID.String() || !event.FinishedAt.Equal(*finished.FinishedAt) {
		t.Errorf("event after committed finish = %+v, headers = %v", event, events[0].Headers)
	}
}

func setupBroker(t *testing.T, ctx context.Context) (config.EventsConfig, *kgo.Client, *kadm.Client) {
	t.Helper()
	value := os.Getenv("BROKER_BROKERS")
	if value == "" {
		t.Fatal("BROKER_BROKERS is required for Kafka integration tests")
	}
	suffix := uuid.NewString()
	settings := config.EventsConfig{
		Brokers: strings.Split(value, ","), TripEventsTopic: "trip.events.test." + suffix,
		CommandsTopic: "trip.commands.test." + suffix, CommandsDLQTopic: "trip.dlq.test." + suffix,
		ConsumerGroup: "trip-service-test-" + suffix,
	}
	client, err := kgo.NewClient(kgo.SeedBrokers(settings.Brokers...))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	admin := kadm.NewClient(client)
	topics := []string{settings.TripEventsTopic, settings.CommandsTopic, settings.CommandsDLQTopic}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		deleted, err := admin.DeleteTopics(cleanup, topics...)
		if err != nil || deleted.Error() != nil {
			t.Errorf("delete integration topics: %v, %v", err, deleted.Error())
		}
	})
	created, err := admin.CreateTopics(ctx, 1, 1, nil, topics...)
	if err != nil || created.Error() != nil {
		t.Fatalf("create integration topics: %v, %v", err, created.Error())
	}
	return settings, client, admin
}

func setupDatabase(t *testing.T, ctx context.Context) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Fatal("DATABASE_URL is required for Kafka integration tests")
	}
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if err := db.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	return db
}

func commandPayload(t *testing.T, id, driver uuid.UUID) []byte {
	t.Helper()
	point := map[string]float64{"latitude": 0, "longitude": 0}
	body, err := json.Marshal(map[string]any{
		"command_id": id, "user_id": uuid.New(), "driver_id": driver, "price": 0,
		"start_point": point, "end_point": point, "issued_at": time.Now().UTC(), "unknown_field": true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func waitForCommit(t *testing.T, ctx context.Context, admin *kadm.Client, settings config.EventsConfig, want int64) {
	t.Helper()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		offsets, _ := admin.FetchOffsets(ctx, settings.ConsumerGroup)
		if offset, ok := offsets.Lookup(settings.CommandsTopic, 0); ok && offset.Err == nil && offset.At >= want {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("Kafka offsets did not reach %d before deadline", want)
		case <-ticker.C:
		}
	}
}

func readRecords(t *testing.T, ctx context.Context, brokers []string, topic string, count int) []*kgo.Record {
	t.Helper()
	client, err := kgo.NewClient(kgo.SeedBrokers(brokers...),
		kgo.ConsumePartitions(map[string]map[int32]kgo.Offset{topic: {0: kgo.NewOffset().AtStart()}}))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var records []*kgo.Record
	for len(records) < count {
		fetched := client.PollRecords(ctx, count-len(records))
		if err := fetched.Err(); err != nil {
			t.Fatalf("read %s: %v", topic, err)
		}
		records = append(records, fetched.Records()...)
	}
	return records
}

func assertDeadLetter(t *testing.T, dead, original *kgo.Record, reason string) {
	t.Helper()
	headers := recordCarrier{record: dead}
	if string(dead.Key) != string(original.Key) || string(dead.Value) != string(original.Value) ||
		headers.Get("dlq.reason") != reason || headers.Get("dlq.error") == "" ||
		headers.Get("dlq.original_topic") != original.Topic || headers.Get("dlq.original_partition") != "0" ||
		headers.Get("dlq.original_offset") != strconv.FormatInt(original.Offset, 10) || headers.Get("dlq.occurred_at") == "" {
		t.Errorf("unexpected DLQ message: %v", dead.Headers)
	}
	if len(original.Headers) > 0 && headers.Get(original.Headers[0].Key) != string(original.Headers[0].Value) {
		t.Error("original Kafka header is missing from DLQ")
	}
}
