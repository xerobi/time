package config

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestDefaults(t *testing.T) {
	c, err := Load(env(map[string]string{"TIME_HOSTNAME": "time.example.com"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.ClockMode != ClockServeOnly || c.NTPPort != 123 || c.NTSPort != 4460 {
		t.Fatalf("unexpected defaults: %+v", c)
	}
	if c.MinSources != 2 || len(c.UpstreamNTS) != 4 || c.Sync.Backend != SyncNone {
		t.Fatalf("unexpected defaults: %+v", c)
	}
	if c.MetricsAddr != "127.0.0.1:9123" {
		t.Fatalf("metrics must default to loopback, got %q", c.MetricsAddr)
	}
}

func TestHostnameRequiredUnlessDev(t *testing.T) {
	if _, err := Load(env(nil)); err == nil || !strings.Contains(err.Error(), "TIME_HOSTNAME is required") {
		t.Fatalf("want hostname error, got %v", err)
	}
	c, err := Load(env(map[string]string{"TIME_DEV": "true"}))
	if err != nil || c.Hostname != "localhost" {
		t.Fatalf("dev mode should default to localhost: %v %+v", err, c)
	}
}

func TestRejectsConfigInjection(t *testing.T) {
	bad := map[string]string{
		"TIME_UPSTREAM_NTS": "good.example.com\nallow 0.0.0.0/0",
		"TIME_RATE_LIMIT":   "interval 1\ncmdport 323",
		"TIME_ALLOW":        "10.0.0.0/8, evil;rm",
	}
	for k, v := range bad {
		_, err := Load(env(map[string]string{"TIME_HOSTNAME": "t.example.com", k: v}))
		if err == nil {
			t.Errorf("%s=%q should be rejected", k, v)
		}
	}
}

func TestSyncValidation(t *testing.T) {
	base := map[string]string{"TIME_HOSTNAME": "t.example.com", "TIME_SYNC_BACKEND": "s3"}
	if _, err := Load(env(base)); err == nil {
		t.Fatal("s3 without credentials must fail")
	}
	base["TIME_SYNC_SECRET"] = "short"
	if _, err := Load(env(base)); err == nil || !strings.Contains(err.Error(), "24 characters") {
		t.Fatalf("short secret must fail: %v", err)
	}
	ok := map[string]string{
		"TIME_HOSTNAME": "t.example.com", "TIME_SYNC_BACKEND": "s3", "TIME_SYNC_ROLE": "leader",
		"TIME_SYNC_SECRET": strings.Repeat("a", 32), "TIME_S3_ENDPOINT": "https://x.r2.cloudflarestorage.com",
		"TIME_S3_BUCKET": "keys", "TIME_S3_ACCESS_KEY": "a", "TIME_S3_SECRET_KEY": "b", "TIME_SYNC_INTERVAL": "30s",
	}
	c, err := Load(env(ok))
	if err != nil {
		t.Fatal(err)
	}
	if c.Sync.Interval != 30*time.Second || c.Sync.Role != RoleLeader || c.Sync.S3.Region != "auto" {
		t.Fatalf("%+v", c.Sync)
	}
}
