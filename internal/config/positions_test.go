package config

import (
	"os"
	"strings"
	"testing"
	"time"
)

const testPushHost = "push.example.test"

func TestPositionsConfigDefaults(t *testing.T) {
	for _, name := range []string{
		"POSITION_CHECK_INTERVAL", "POSITION_STALE_AFTER", "POSITION_WORKERS", "POSITION_QUEUE_SIZE", "PUSH_REQUEST_TIMEOUT",
		"POSITION_SCAN_BATCH_SIZE",
	} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv(pushHTTPURLVar, "http://"+testPushHost)
	t.Setenv(pushGRPCAddrVar, testPushHost+":9090")
	config, err := getPositionsConfig()
	if err != nil {
		t.Fatal(err)
	}
	if config.CheckInterval != 30*time.Second || config.StaleAfter != time.Minute || config.Workers != 4 ||
		config.QueueSize != 100 || config.ScanBatchSize != 100 ||
		config.PushRequestTimeout != time.Second || config.PushHTTPURL != nil ||
		config.PushGRPCAddr != testPushHost+":9090" {
		t.Errorf("positions defaults = %+v", config)
	}
}

func TestPositionsConfigOverrides(t *testing.T) {
	setPositionsEnv(t)
	config, err := getPositionsConfig()
	if err != nil {
		t.Fatal(err)
	}
	if config.CheckInterval != 5*time.Second || config.StaleAfter != 20*time.Second || config.Workers != 2 ||
		config.QueueSize != 12 || config.ScanBatchSize != 25 || config.PushRequestTimeout != 150*time.Millisecond {
		t.Errorf("positions overrides = %+v", config)
	}
}

func TestInvalidPositionsConfig(t *testing.T) {
	for _, test := range []struct{ name, value string }{
		{"POSITION_CHECK_INTERVAL", ""},
		{"POSITION_STALE_AFTER", "0s"},
		{"POSITION_WORKERS", "-1"},
		{"POSITION_QUEUE_SIZE", "nope"},
		{"POSITION_SCAN_BATCH_SIZE", "0"},
		{"PUSH_REQUEST_TIMEOUT", "bad-duration"},
		{pushHTTPURLVar, ""},
		{pushHTTPURLVar, testPushHost},
		{pushHTTPURLVar, "ftp://" + testPushHost},
		{pushGRPCAddrVar, ""},
		{pushGRPCAddrVar, testPushHost},
		{pushGRPCAddrVar, testPushHost + ":65536"},
	} {
		t.Run(test.name+"="+test.value, func(t *testing.T) {
			setPositionsEnv(t)
			if test.name == pushHTTPURLVar {
				if err := os.Unsetenv(pushGRPCAddrVar); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv(test.name, test.value)
			_, err := getPositionsConfig()
			if err == nil || !strings.Contains(err.Error(), test.name) {
				t.Fatalf("getPositionsConfig() error = %v, want %s", err, test.name)
			}
		})
	}
}

func TestPositionsHTTPFallback(t *testing.T) {
	setPositionsEnv(t)
	if err := os.Unsetenv(pushGRPCAddrVar); err != nil {
		t.Fatal(err)
	}
	cfg, err := getPositionsConfig()
	if err != nil || cfg.PushHTTPURL == nil || cfg.PushHTTPURL.Host != testPushHost {
		t.Fatalf("positions HTTP fallback = %+v, %v", cfg, err)
	}
}

func setPositionsEnv(t *testing.T) {
	t.Helper()
	t.Setenv("POSITION_CHECK_INTERVAL", "5s")
	t.Setenv("POSITION_STALE_AFTER", "20s")
	t.Setenv("POSITION_WORKERS", "2")
	t.Setenv("POSITION_QUEUE_SIZE", "12")
	t.Setenv("POSITION_SCAN_BATCH_SIZE", "25")
	t.Setenv("PUSH_REQUEST_TIMEOUT", "150ms")
	t.Setenv(pushHTTPURLVar, "https://"+testPushHost)
	t.Setenv(pushGRPCAddrVar, testPushHost+":9090")
}
