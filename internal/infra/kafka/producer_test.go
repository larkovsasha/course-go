package kafka

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/larkovsasha/course-go/internal/domain/trip"
)

func TestCompletedTripRecord(t *testing.T) {
	start := time.Date(2026, 12, 9, 3, 0, 0, 0, time.FixedZone("local", 3*3600))
	end := start.Add(time.Minute)
	value := trip.Trip{
		ID: uuid.New(), DriverID: uuid.New(), UserID: uuid.New(), Price: 900, StartedAt: start, FinishedAt: &end,
	}
	record, err := completedRecord("trip.events.test", value, end)
	if err != nil {
		t.Fatal(err)
	}
	var body completedEvent
	if err := json.Unmarshal(record.Value, &body); err != nil {
		t.Fatal(err)
	}
	if body.ID == uuid.Nil || body.Type != completedEventType || body.TripID != value.ID || body.UserID != value.UserID ||
		body.DriverID != value.DriverID || body.Price != value.Price || body.StartedAt != start.UTC() ||
		body.FinishedAt != end.UTC() || body.OccurredAt != end.UTC() || string(record.Key) != value.ID.String() {
		t.Errorf("record key = %q, body = %+v", record.Key, body)
	}
	headers := recordCarrier{record: record}
	if headers.Get("event_type") != body.Type || headers.Get("event_id") != body.ID.String() ||
		headers.Get("content-type") != "application/json" {
		t.Errorf("unexpected event headers: %v", record.Headers)
	}
}
