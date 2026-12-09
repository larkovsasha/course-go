package config

import (
	"errors"
	"net/url"
	"os"
	"time"
)

const (
	pushHTTPURLVar  = "PUSH_HTTP_URL"
	pushGRPCAddrVar = "PUSH_GRPC_ADDR"
)

type PositionsConfig struct {
	CheckInterval      time.Duration
	StaleAfter         time.Duration
	Workers            int
	QueueSize          int
	ScanBatchSize      int
	PushHTTPURL        *url.URL
	PushGRPCAddr       string
	PushRequestTimeout time.Duration
}

func getPositionsConfig() (PositionsConfig, error) {
	checkInterval, err := durationOrDefault("POSITION_CHECK_INTERVAL", 30*time.Second)
	if err != nil {
		return PositionsConfig{}, err
	}
	staleAfter, err := durationOrDefault("POSITION_STALE_AFTER", time.Minute)
	if err != nil {
		return PositionsConfig{}, err
	}
	workers, err := positiveAmountOrDefault("POSITION_WORKERS", 4)
	if err != nil {
		return PositionsConfig{}, err
	}
	queueSize, err := positiveAmountOrDefault("POSITION_QUEUE_SIZE", 100)
	if err != nil {
		return PositionsConfig{}, err
	}
	scanBatchSize, err := positiveAmountOrDefault("POSITION_SCAN_BATCH_SIZE", 100)
	if err != nil {
		return PositionsConfig{}, err
	}
	pushTimeout, err := durationOrDefault("PUSH_REQUEST_TIMEOUT", time.Second)
	if err != nil {
		return PositionsConfig{}, err
	}
	var pushURL *url.URL
	grpcAddr, useGRPC := os.LookupEnv(pushGRPCAddrVar)
	if useGRPC {
		if err := validateAddress(pushGRPCAddrVar, grpcAddr, false); err != nil {
			return PositionsConfig{}, err
		}
	} else {
		address, err := readField(pushHTTPURLVar)
		if err != nil {
			return PositionsConfig{}, err
		}
		pushURL, err = url.Parse(address)
		if err != nil || pushURL.Hostname() == "" || (pushURL.Scheme != "http" && pushURL.Scheme != "https") {
			return PositionsConfig{}, errors.New("PUSH_HTTP_URL must be an absolute HTTP or HTTPS URL with a host")
		}
	}

	return PositionsConfig{
		CheckInterval:      checkInterval,
		StaleAfter:         staleAfter,
		Workers:            workers,
		QueueSize:          queueSize,
		ScanBatchSize:      scanBatchSize,
		PushHTTPURL:        pushURL,
		PushGRPCAddr:       grpcAddr,
		PushRequestTimeout: pushTimeout,
	}, nil
}

func durationOrDefault(name string, fallback time.Duration) (time.Duration, error) {
	value, exists := os.LookupEnv(name)
	if !exists {
		return fallback, nil
	}
	return parseDuration(name, value)
}

func positiveAmountOrDefault(name string, fallback int) (int, error) {
	value, exists := os.LookupEnv(name)
	if !exists {
		return fallback, nil
	}
	amount, err := parseAmount(name, value, 1)
	return int(amount), err
}
