// Package app wires the components together and owns the process lifecycle.
package app

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/xerobi/time/internal/chrony"
	"github.com/xerobi/time/internal/config"
	"github.com/xerobi/time/internal/fsutil"
	"github.com/xerobi/time/internal/keysync"
	"github.com/xerobi/time/internal/metrics"
	"github.com/xerobi/time/internal/tlsmgr"
	"github.com/xerobi/time/internal/version"
)

// Run is the main service entry point. It returns the process exit code.
func Run() int {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "xerobi/time: invalid configuration:\n%s\n\nSee https://github.com/xerobi/time#configuration\n", indent(err.Error()))
		return 2
	}
	log := newLogger(cfg)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, cfg, log); err != nil {
		log.Error("fatal", "err", err)
		return 1
	}
	log.Info("shut down cleanly")
	return 0
}

func indent(s string) string { return "  " + strings.ReplaceAll(s, "\n", "\n  ") }

func newLogger(cfg *config.Config) *slog.Logger {
	var lvl slog.Level
	_ = lvl.UnmarshalText([]byte(cfg.LogLevel))
	opts := &slog.HandlerOptions{Level: lvl}
	if cfg.LogFormat == "json" {
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, opts))
}

func run(ctx context.Context, cfg *config.Config, log *slog.Logger) error {
	log.Info("starting", "version", version.Version, "commit", version.Commit, "hostname", cfg.Hostname,
		"clock_mode", cfg.ClockMode, "sync", cfg.Sync.Backend)

	names := []string{"_chrony", "chrony"}
	if cfg.ChronyUser != "" {
		names = []string{cfg.ChronyUser}
	}
	owner, err := fsutil.LookupOwner(names...)
	if err != nil {
		return err
	}
	paths := chrony.NewPaths(cfg.RunDir)

	for dir, mode := range map[string]os.FileMode{
		filepath.Dir(paths.Socket): 0o750,
		cfg.StateDir:               0o750,
	} {
		if err := fsutil.MkdirOwned(dir, mode, owner); err != nil {
			return fmt.Errorf("prepare %s: %w", dir, err)
		}
	}
	if err := os.Chmod(cfg.RunDir, 0o755); err != nil {
		return err
	}

	// --- TLS certificate for NTS-KE ---
	tm := &tlsmgr.Manager{
		Hostname: cfg.Hostname, CertSrc: cfg.CertFile, KeySrc: cfg.KeyFile,
		DestCert: paths.Cert, DestKey: paths.Key, Dev: cfg.Dev, Owner: owner,
	}
	bundle, err := tm.Load()
	if err != nil {
		return fmt.Errorf("TLS certificate: %w\n  NTS needs a certificate for %s in %s and %s (see docs/certificates.md), or set TIME_DEV=true to try it out", err, cfg.Hostname, cfg.CertFile, cfg.KeyFile)
	}
	if cfg.Dev {
		log.Warn("TIME_DEV is on: using a self-signed certificate. Real NTS clients will reject it. Do not run this in production.")
	}
	if err := tm.Install(bundle); err != nil {
		return fmt.Errorf("install TLS certificate: %w", err)
	}
	log.Info("TLS certificate ready", "subject", bundle.Subject, "expires", bundle.NotAfter.UTC().Format(time.DateOnly))

	// --- shared NTS keys (cluster mode) ---
	var syncer *keysync.Syncer
	if cfg.Sync.Backend != config.SyncNone {
		store, err := keysync.NewStore(cfg.Sync)
		if err != nil {
			return err
		}
		syncer = keysync.New(cfg.Sync, store, cfg.StateDir, owner, log)
		log.Info("cluster key sync enabled", "role", cfg.Sync.Role, "store", store.String(), "interval", cfg.Sync.Interval)
		if err := syncer.Bootstrap(ctx); err != nil {
			return err
		}
	}

	// --- chrony ---
	conf, err := chrony.Render(cfg, paths, version.Version)
	if err != nil {
		return err
	}
	if cfg.ExtraConf != "" {
		extra, err := os.ReadFile(cfg.ExtraConf)
		if err != nil {
			return fmt.Errorf("TIME_EXTRA_CONF: %w", err)
		}
		conf = append(conf, []byte("\n# ---- TIME_EXTRA_CONF ----\n")...)
		conf = append(conf, extra...)
	}
	if err := fsutil.WriteFileAtomic(paths.Conf, conf, 0o644, fsutil.Owner{}); err != nil {
		return err
	}
	runAs := ""
	if owner.Valid {
		runAs = owner.Name
	}
	args := chrony.Args(cfg, paths, runAs)
	if err := chrony.Preflight("chronyd", args); err != nil {
		return fmt.Errorf("generated chrony configuration was rejected by chronyd: %w", err)
	}

	daemon := chrony.NewDaemon("chronyd", args, log)
	ctl := chrony.Ctl{Socket: paths.Socket}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	spawn := func(f func()) { wg.Add(1); go func() { defer wg.Done(); f() }() }

	if cfg.MetricsAddr != "" {
		src := &metrics.Source{Ctl: ctl, Daemon: daemon, CertExp: tm.NotAfter, Hostname: cfg.Hostname}
		if syncer != nil {
			src.Sync = func() (keysync.Stats, bool) { return syncer.Stats(), true }
		}
		spawn(func() {
			log.Info("metrics and health endpoint listening", "addr", cfg.MetricsAddr)
			if err := src.Serve(ctx, cfg.MetricsAddr); err != nil {
				log.Error("metrics server failed", "err", err)
			}
		})
	}
	spawn(func() { watchCert(ctx, tm, daemon, log, cfg.CertCheck) })
	if syncer != nil {
		spawn(func() { syncer.Run(ctx, daemon) })
	}

	err = daemon.Run(ctx)
	cancel()
	wg.Wait()
	return err
}

// watchCert reloads the certificate when the source files change. chronyd only
// reads certificates at start-up, so a change means a (sub-second) restart.
func watchCert(ctx context.Context, tm *tlsmgr.Manager, d *chrony.Daemon, log *slog.Logger, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	var lastBad, lastExpiry time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		b, err := tm.Load()
		if err != nil {
			if time.Since(lastBad) > time.Hour {
				log.Warn("ignoring unusable TLS certificate; keeping the installed one", "err", err)
				lastBad = time.Now()
			}
			continue
		}
		if left := time.Until(b.NotAfter); left < 14*24*time.Hour && time.Since(lastExpiry) > 12*time.Hour {
			log.Warn("TLS certificate expires soon; check your renewal job", "expires", b.NotAfter.UTC().Format(time.DateOnly))
			lastExpiry = time.Now()
		}
		if !tm.Changed(b) {
			continue
		}
		log.Info("new TLS certificate found, reloading chronyd", "expires", b.NotAfter.UTC().Format(time.DateOnly))
		if err := d.Do(ctx, func() error { return tm.Install(b) }); err != nil {
			log.Error("cannot install new TLS certificate", "err", err)
		}
	}
}

// HealthCheck is the Docker HEALTHCHECK: exit 0 only when chronyd is synchronised.
func HealthCheck() int {
	run := os.Getenv("TIME_RUN_DIR")
	if run == "" {
		run = config.DefaultRunDir
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	t, err := chrony.Ctl{Socket: chrony.NewPaths(run).Socket}.Tracking(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "unhealthy:", err)
		return 1
	}
	if !t.Synchronised() {
		fmt.Fprintf(os.Stderr, "unhealthy: not synchronised (stratum %d, leap status %q)\n", t.Stratum, t.Leap)
		return 1
	}
	fmt.Printf("healthy: stratum %d, offset %+.6fs\n", t.Stratum, t.SystemOffset)
	return 0
}

// GenKey prints a fresh random value suitable for TIME_SYNC_SECRET.
func GenKey() int {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println(hex.EncodeToString(b))
	return 0
}

// ChronyVersion returns chronyd's version string for diagnostics.
func ChronyVersion() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "chronyd", "--version").Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

// Status prints a human-readable summary of a running server (docker exec <name> timed status).
// Exit code 0 when synchronised, 1 otherwise.
func Status() int {
	run := os.Getenv("TIME_RUN_DIR")
	if run == "" {
		run = config.DefaultRunDir
	}
	paths := chrony.NewPaths(run)
	ctl := chrony.Ctl{Socket: paths.Socket}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	fmt.Printf("xerobi/time %s (%s)\n", version.Version, version.Commit)
	if cfg, err := config.Load(os.Getenv); err == nil {
		sync := cfg.Sync.Backend
		if sync != config.SyncNone {
			sync += " (" + cfg.Sync.Role + ")"
		}
		fmt.Printf("%-13s %s\n%-13s %s\n%-13s %s\n", "hostname", cfg.Hostname, "clock mode", cfg.ClockMode, "key sync", sync)
	}
	fmt.Println()

	t, err := ctl.Tracking(ctx)
	if err != nil {
		fmt.Printf("%-13s chronyd is not reachable: %v\n", "state", err)
		return 1
	}
	state := "synchronised"
	if !t.Synchronised() {
		state = fmt.Sprintf("NOT synchronised (leap status %q)", t.Leap)
	}
	fmt.Printf("%-13s %s\n%-13s %d\n%-13s %+.6f s (system clock vs NTP time)\n", "state", state, "stratum", t.Stratum, "offset", t.SystemOffset)
	if src, err := ctl.Sources(ctx); err == nil {
		fmt.Printf("%-13s %d configured, %d reachable, %d in use\n", "upstreams", src.Total, src.Reachable, src.Selected+src.Combined)
	}
	if st, err := ctl.ServerStats(ctx); err == nil {
		fmt.Printf("%-13s NTP %d requests (%d dropped), NTS-KE %d sessions (%d dropped), %d authenticated\n",
			"served", st.NTPReceived, st.NTPDropped, st.NTSKEAccepted, st.NTSKEDropped, st.AuthenticatedNTP)
	}
	if exp, err := certExpiry(paths.Cert); err == nil {
		days := int(time.Until(exp).Hours() / 24)
		fmt.Printf("%-13s valid until %s (%d days)\n", "certificate", exp.UTC().Format(time.DateOnly), days)
	} else {
		fmt.Printf("%-13s unavailable: %v\n", "certificate", err)
	}
	if t.Synchronised() {
		return 0
	}
	return 1
}

func certExpiry(path string) (time.Time, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return time.Time{}, err
	}
	blk, _ := pem.Decode(b)
	if blk == nil {
		return time.Time{}, fmt.Errorf("no PEM certificate in %s", path)
	}
	c, err := x509.ParseCertificate(blk.Bytes)
	if err != nil {
		return time.Time{}, err
	}
	return c.NotAfter, nil
}
