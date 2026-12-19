package tlsmgr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xerobi/time/internal/fsutil"
)

func write(t *testing.T, dir, name string, b []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func newMgr(t *testing.T, host string, cert, key []byte) *Manager {
	dir := t.TempDir()
	return &Manager{
		Hostname: host,
		CertSrc:  write(t, dir, "c.pem", cert), KeySrc: write(t, dir, "k.pem", key),
		DestCert: filepath.Join(dir, "out", "c.pem"), DestKey: filepath.Join(dir, "out", "k.pem"),
		Owner: fsutil.Owner{},
	}
}

func TestLoadInstallAndChange(t *testing.T) {
	c, k, err := GenerateSelfSigned("time.example.com", time.Hour*24)
	if err != nil {
		t.Fatal(err)
	}
	m := newMgr(t, "time.example.com", c, k)
	b, err := m.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !m.Changed(b) {
		t.Fatal("first load must count as changed")
	}
	if err := m.Install(b); err != nil {
		t.Fatal(err)
	}
	if m.Changed(b) || m.NotAfter().IsZero() {
		t.Fatal("installed bundle must not be reported as changed")
	}
	if fi, _ := os.Stat(m.DestKey); fi.Mode().Perm() != 0o640 {
		t.Fatalf("key mode %v", fi.Mode().Perm())
	}
}

func TestRejects(t *testing.T) {
	c, k, _ := GenerateSelfSigned("time.example.com", time.Hour*24)
	if _, err := newMgr(t, "other.example.com", c, k).Load(); err == nil || !strings.Contains(err.Error(), "not valid for") {
		t.Fatalf("wrong host must be rejected: %v", err)
	}
	_, k2, _ := GenerateSelfSigned("time.example.com", time.Hour*24)
	if _, err := newMgr(t, "time.example.com", c, k2).Load(); err == nil {
		t.Fatal("mismatched key must be rejected")
	}
	ec, ek, _ := GenerateSelfSigned("time.example.com", -time.Minute)
	if _, err := newMgr(t, "time.example.com", ec, ek).Load(); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired cert must be rejected: %v", err)
	}
}

func TestDevSelfSigned(t *testing.T) {
	m := &Manager{Hostname: "localhost", CertSrc: "/nonexistent/c", KeySrc: "/nonexistent/k", Dev: true}
	b1, err := m.Load()
	if err != nil {
		t.Fatal(err)
	}
	b2, _ := m.Load()
	if b1.Hash != b2.Hash {
		t.Fatal("dev cert must be stable within a process (else the watcher restarts chronyd forever)")
	}
	m.Dev = false
	if _, err := m.Load(); err == nil {
		t.Fatal("missing files must fail outside dev mode")
	}
}
