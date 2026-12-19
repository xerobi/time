package chrony

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xerobi/time/internal/config"
)

func testConfig(t *testing.T, extra map[string]string) *config.Config {
	t.Helper()
	m := map[string]string{"TIME_HOSTNAME": "time.example.com"}
	for k, v := range extra {
		m[k] = v
	}
	c, err := config.Load(func(k string) string { return m[k] })
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRender(t *testing.T) {
	p := NewPaths("/run/x")
	out, _ := Render(testConfig(t, nil), p, "test")
	s := string(out)
	for _, want := range []string{
		"server time.cloudflare.com iburst nts", "authselectmode require", "minsources 2",
		"cmdport 0", "bindcmdaddress /run/x/chrony/chronyd.sock", "ntsrotate 604800", "\nallow\n",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q in:\n%s", want, s)
		}
	}
	if strings.Contains(s, "makestep") {
		t.Error("serve-only mode must not step the clock")
	}
}

func TestRenderVariants(t *testing.T) {
	p := NewPaths("/run/x")
	out, _ := Render(testConfig(t, map[string]string{
		"TIME_CLOCK_MODE": "discipline", "TIME_UPSTREAM_NTP": "pool.ntp.org", "TIME_ALLOW": "10.0.0.0/8,192.0.2.1",
		"TIME_SYNC_BACKEND": "file", "TIME_SYNC_PATH": "/x", "TIME_SYNC_SECRET": strings.Repeat("s", 30),
		"TIME_NTS_NTP_SERVER": "node1.example.com",
	}), p, "test")
	s := string(out)
	for _, want := range []string{"makestep 1 3", "authselectmode prefer", "server pool.ntp.org iburst\n", "allow 10.0.0.0/8", "allow 192.0.2.1", "ntsrotate 31536000", "ntsntpserver node1.example.com"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestArgs(t *testing.T) {
	p := NewPaths("/run/x")
	got := strings.Join(Args(testConfig(t, map[string]string{"TIME_IP_VERSION": "4"}), p, "_chrony"), " ")
	if got != "-d -f /run/x/chrony.conf -x -4 -F 1 -u _chrony" {
		t.Fatal(got)
	}
	got = strings.Join(Args(testConfig(t, map[string]string{"TIME_CLOCK_MODE": "discipline", "TIME_SCFILTER": "false"}), p, ""), " ")
	if got != "-d -f /run/x/chrony.conf" {
		t.Fatal(got)
	}
}

// The generated file must be accepted by the real chronyd, when installed.
func TestRenderedConfigAcceptedByChronyd(t *testing.T) {
	bin, err := exec.LookPath("chronyd")
	if err != nil {
		t.Skip("chronyd not installed")
	}
	dir := t.TempDir()
	p := NewPaths(dir)
	cfg := testConfig(t, map[string]string{"TIME_STATE_DIR": dir, "TIME_NTS_NTP_SERVER": "n1.example.com", "TIME_UPSTREAM_NTP": "pool.ntp.org"})
	out, _ := Render(cfg, p, "test")
	if err := os.WriteFile(p.Conf, out, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Preflight(bin, Args(cfg, p, "")); err != nil {
		// Distro chrony packages ship a mandatory-access-control profile (AppArmor on
		// Ubuntu/Debian, SELinux on Fedora/RHEL) that only lets chronyd read configs from
		// its own paths, so it cannot open a file in the test's temp dir. That says
		// nothing about the config itself; the container has no such profile.
		if strings.Contains(err.Error(), "Permission denied") {
			t.Skipf("host policy (AppArmor/SELinux) prevents chronyd from reading the temp config: %v", err)
		}
		t.Fatalf("chronyd rejected generated config: %v\n%s", err, out)
	}
}

func fakeDaemon(t *testing.T, script string) *Daemon {
	t.Helper()
	return NewDaemon("sh", []string{"-c", script}, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})))
}

func TestDaemonDoRunsWhileStopped(t *testing.T) {
	d := fakeDaemon(t, "trap 'exit 0' TERM; while :; do sleep 0.1; done")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = d.Run(ctx); close(done) }()
	waitFor(t, d.Running)

	var sawStopped atomic.Bool
	if err := d.Do(ctx, func() error { sawStopped.Store(!d.Running()); return nil }); err != nil {
		t.Fatal(err)
	}
	if !sawStopped.Load() {
		t.Fatal("fn must run while the daemon is stopped")
	}
	waitFor(t, d.Running)
	cancel()
	<-done
	if d.Running() {
		t.Fatal("daemon should be stopped after cancel")
	}
}

func TestDaemonRestartsAfterCrash(t *testing.T) {
	flag := filepath.Join(t.TempDir(), "n")
	d := fakeDaemon(t, "echo x >> "+flag+"; sleep 0.2; exit 3")
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_ = d.Run(ctx)
	b, _ := os.ReadFile(flag)
	if n := strings.Count(string(b), "x"); n < 2 {
		t.Fatalf("expected restarts after crash, got %d starts", n)
	}
	if d.Restarts() < 1 {
		t.Fatal("restart counter not incremented")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for i := 0; i < 100; i++ {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("condition not met in time")
}
