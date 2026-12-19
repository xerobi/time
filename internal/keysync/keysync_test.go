package keysync

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xerobi/time/internal/config"
	"github.com/xerobi/time/internal/fsutil"
)

const secret = "0123456789abcdef0123456789abcdef"

func TestSealOpen(t *testing.T) {
	pt := []byte("NKS1\nsome keys")
	blob, err := Seal(secret, pt)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(blob, []byte("some keys")) {
		t.Fatal("plaintext leaked into blob")
	}
	got, err := Open(secret, blob)
	if err != nil || !bytes.Equal(got, pt) {
		t.Fatalf("roundtrip failed: %v", err)
	}
	if _, err := Open("another-secret-another-secret-xx", blob); !errors.Is(err, ErrBadSecret) {
		t.Fatalf("want ErrBadSecret, got %v", err)
	}
	blob[len(blob)-1] ^= 1
	if _, err := Open(secret, blob); err == nil {
		t.Fatal("tampering must be detected")
	}
	if _, err := Open(secret, []byte("junk")); err == nil {
		t.Fatal("junk must be rejected")
	}
}

// AWS's published "get-vanilla" Signature V4 test vector.
func TestSigV4Vector(t *testing.T) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://example.amazonaws.com/", nil)
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC)
	signV4(req, sha256Hex(nil), "AKIDEXAMPLE", "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY", "us-east-1", "service", ts)
	want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/service/aws4_request, SignedHeaders=host;x-amz-date, Signature=5fa00fa31553b73ebf1942676e86291e8372ff2a2260956d9b8aae1d763fbf31"
	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("signature mismatch\n got %s\nwant %s", got, want)
	}
}

func TestS3Store(t *testing.T) {
	var mu sync.Mutex
	var stored []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=AK/") || r.Header.Get("X-Amz-Content-Sha256") == "" {
			http.Error(w, "unsigned", http.StatusForbidden)
			return
		}
		if r.URL.Path != "/bucket/pfx/nts-keys.bin" {
			http.Error(w, "bad path "+r.URL.Path, 400)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case "PUT":
			stored, _ = io.ReadAll(r.Body)
		case "GET":
			if stored == nil {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(stored)
		}
	}))
	defer srv.Close()
	s := NewS3Store(config.S3{Endpoint: srv.URL, Bucket: "bucket", Prefix: "pfx", Region: "auto", AccessKey: "AK", SecretKey: "SK"})
	ctx := context.Background()
	if _, err := s.Get(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if err := s.Put(ctx, []byte("hello")); err != nil {
		t.Fatal(err)
	}
	if b, err := s.Get(ctx); err != nil || string(b) != "hello" {
		t.Fatalf("got %q %v", b, err)
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

type fakeApplier struct{ calls int }

func (f *fakeApplier) Do(_ context.Context, fn func() error) error { f.calls++; return fn() }

func newSyncer(t *testing.T, role string, store Store, state string) *Syncer {
	t.Helper()
	cfg := config.Sync{Backend: config.SyncFile, Role: role, Secret: secret, Interval: time.Second, BootWait: time.Second}
	return New(cfg, store, state, fsutil.Owner{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestLeaderFollowerFlow(t *testing.T) {
	ctx := context.Background()
	store := &FileStore{Path: filepath.Join(t.TempDir(), "shared.bin")}
	ldir, fdir := t.TempDir(), t.TempDir()
	leader, follower := newSyncer(t, config.RoleLeader, store, ldir), newSyncer(t, config.RoleFollower, store, fdir)

	if err := leader.Bootstrap(ctx); err != nil { // nothing published yet: fine for a leader
		t.Fatal(err)
	}
	// chronyd would now create its keys; the leader publishes them.
	mustWrite(t, filepath.Join(ldir, KeyFileName), "keys-v1")
	leader.leaderTick(ctx)
	if leader.Stats().Uploads != 1 {
		t.Fatal("leader did not publish")
	}
	leader.leaderTick(ctx) // unchanged: no second upload
	if leader.Stats().Uploads != 1 {
		t.Fatal("leader re-published unchanged keys")
	}

	if err := follower.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(fdir, KeyFileName)); string(b) != "keys-v1" {
		t.Fatalf("follower did not adopt keys at boot: %q", b)
	}
	ap := &fakeApplier{}
	follower.followerTick(ctx, ap)
	if ap.calls != 0 {
		t.Fatal("follower restarted chronyd although keys are unchanged")
	}

	// Rotation on the leader.
	mustWrite(t, filepath.Join(ldir, KeyFileName), "keys-v2")
	leader.leaderTick(ctx)
	follower.followerTick(ctx, ap)
	if b, _ := os.ReadFile(filepath.Join(fdir, KeyFileName)); string(b) != "keys-v2" || ap.calls != 1 {
		t.Fatalf("follower did not apply rotation: %q calls=%d", b, ap.calls)
	}
	// chronyd rewrites the file on shutdown in a different byte layout: must not cause a restart loop.
	mustWrite(t, filepath.Join(fdir, KeyFileName), "keys-v2-reserialised")
	follower.followerTick(ctx, ap)
	if ap.calls != 1 {
		t.Fatal("follower restarted again for an unchanged remote")
	}
}

func TestBootstrapWrongSecretIsFatal(t *testing.T) {
	store := &FileStore{Path: filepath.Join(t.TempDir(), "s.bin")}
	blob, _ := Seal("some-other-secret-some-other-secret", []byte("x"))
	if err := store.Put(context.Background(), blob); err != nil {
		t.Fatal(err)
	}
	if err := newSyncer(t, config.RoleFollower, store, t.TempDir()).Bootstrap(context.Background()); !errors.Is(err, ErrBadSecret) {
		t.Fatalf("want ErrBadSecret, got %v", err)
	}
}

func TestFollowerBootWaitsThenProceeds(t *testing.T) {
	store := &FileStore{Path: filepath.Join(t.TempDir(), "never.bin")}
	start := time.Now()
	if err := newSyncer(t, config.RoleFollower, store, t.TempDir()).Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 900*time.Millisecond || d > 5*time.Second {
		t.Fatalf("unexpected wait %v", d)
	}
}
