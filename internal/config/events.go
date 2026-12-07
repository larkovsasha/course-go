package config

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
)

const brokersVar = "BROKER_BROKERS"

type EventsConfig struct {
	Brokers          []string
	TripEventsTopic  string
	CommandsTopic    string
	CommandsDLQTopic string
	ConsumerGroup    string
}

func getEventsConfig() (EventsConfig, error) {
	value, err := readField(brokersVar)
	if err != nil {
		return EventsConfig{}, err
	}
	brokers := strings.Split(value, ",")
	for i, broker := range brokers {
		brokers[i] = strings.TrimSpace(broker)
		if err := validateAddress(brokersVar, brokers[i], false); err != nil {
			return EventsConfig{}, err
		}
	}

	cfg := EventsConfig{Brokers: brokers}
	for _, option := range []struct {
		name     string
		fallback string
		target   *string
	}{
		{"TRIP_EVENTS_TOPIC", "trip.events.v1", &cfg.TripEventsTopic},
		{"TRIP_COMMANDS_TOPIC", "trip.commands.v1", &cfg.CommandsTopic},
		{"TRIP_COMMANDS_DLQ_TOPIC", "trip.commands.v1.dlq", &cfg.CommandsDLQTopic},
		{"CONSUMER_GROUP", "trip-service", &cfg.ConsumerGroup},
	} {
		value, err := envOrDefault(option.name, option.fallback)
		if err != nil {
			return EventsConfig{}, err
		}
		*option.target = value
	}
	return cfg, nil
}

func envOrDefault(name, fallback string) (string, error) {
	if value, exists := os.LookupEnv(name); exists {
		if strings.TrimSpace(value) == "" {
			return "", fmt.Errorf("environment variable %s must not be empty", name)
		}
		return value, nil
	}
	return fallback, nil
}

func addressOrDefault(name, fallback string, listen bool) (string, error) {
	value, err := envOrDefault(name, fallback)
	if err != nil {
		return "", err
	}
	return value, validateAddress(name, value, listen)
}

func validateAddress(name, value string, listen bool) error {
	host, port, err := net.SplitHostPort(value)
	if err != nil || (!listen && host == "") || strings.ContainsAny(host, "/ \t\r\n") {
		return fmt.Errorf("%s must be a host:port address", name)
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || (!listen && number == 0) {
		return fmt.Errorf("%s has an invalid TCP port", name)
	}
	return nil
}
