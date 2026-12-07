package config

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestLab4Defaults(t *testing.T) {
	for _, name := range []string{
		"GRPC_ADDR", "TRIP_EVENTS_TOPIC", "TRIP_COMMANDS_TOPIC", "TRIP_COMMANDS_DLQ_TOPIC", "CONSUMER_GROUP",
	} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	address, err := addressOrDefault("GRPC_ADDR", ":9091", true)
	if err != nil || address != ":9091" {
		t.Fatalf("gRPC listen address = %q, %v", address, err)
	}
	t.Setenv(brokersVar, "broker.example.test:9092, [::1]:9093")
	cfg, err := getEventsConfig()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.Brokers, []string{"broker.example.test:9092", "[::1]:9093"}) ||
		cfg.TripEventsTopic != "trip.events.v1" || cfg.CommandsTopic != "trip.commands.v1" ||
		cfg.CommandsDLQTopic != "trip.commands.v1.dlq" || cfg.ConsumerGroup != "trip-service" {
		t.Errorf("event defaults = %+v", cfg)
	}
}

func TestInvalidEventsConfig(t *testing.T) {
	for _, scenario := range []struct{ name, value string }{
		{brokersVar, ""},
		{brokersVar, "broker.example.test:9092,"},
		{brokersVar, ":9092"},
		{brokersVar, "broker.example.test:0"},
		{"TRIP_EVENTS_TOPIC", " "},
		{"CONSUMER_GROUP", ""},
	} {
		t.Run(scenario.name+"="+scenario.value, func(t *testing.T) {
			t.Setenv(brokersVar, "broker.example.test:9092")
			t.Setenv(scenario.name, scenario.value)
			_, err := getEventsConfig()
			if err == nil || !strings.Contains(err.Error(), scenario.name) {
				t.Fatalf("getEventsConfig() error = %v, want %s", err, scenario.name)
			}
		})
	}
}
