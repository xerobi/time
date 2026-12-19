package keysync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/xerobi/time/internal/config"
	"github.com/xerobi/time/internal/fsutil"
)

// KeyFileName is the file chronyd keeps its server NTS keys in (inside ntsdumpdir).
const KeyFileName = "ntskeys"

// Applier runs fn while chronyd is stopped (see chrony.Daemon.Do).
type Applier interface {
	Do(ctx context.Context, fn func() error) error
}

// Stats are exposed as metrics.
type Stats struct {
	Role        string
	LastSuccess time.Time
	Errors      int64
	Applies     int64
	Uploads     int64
}

// Syncer implements the leader/follower protocol.
//
//   - The leader's chronyd generates and rotates the NTS keys. The leader
//     publishes every new version of its key file.
//   - Followers never rotate (ntsrotate is set to a year). They poll the store
//     and, when the leader's keys change, briefly stop chronyd, swap the file
//     and start it again. Clients' existing cookies stay valid across the swap
//     because chronyd keeps previous keys for decryption.
type Syncer struct {
	cfg     config.Sync
	store   Store
	keyFile string
	owner   fsutil.Owner
	log     *slog.Logger

	appliedHash  string // follower: hash of the last remote plaintext applied
	uploadedHash string // leader: hash of the last local file published
	uploadedAt   time.Time

	lastOK  atomic.Int64
	errs    atomic.Int64
	applies atomic.Int64
	uploads atomic.Int64
}

// New creates a Syncer. stateDir is chronyd's ntsdumpdir.
func New(cfg config.Sync, store Store, stateDir string, owner fsutil.Owner, log *slog.Logger) *Syncer {
	return &Syncer{cfg: cfg, store: store, keyFile: filepath.Join(stateDir, KeyFileName), owner: owner, log: log}
}

func hash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// Stats returns a snapshot for metrics.
func (s *Syncer) Stats() Stats {
	st := Stats{Role: s.cfg.Role, Errors: s.errs.Load(), Applies: s.applies.Load(), Uploads: s.uploads.Load()}
	if v := s.lastOK.Load(); v != 0 {
		st.LastSuccess = time.Unix(v, 0)
	}
	return st
}

func (s *Syncer) fail(msg string, err error) {
	s.errs.Add(1)
	s.log.Warn(msg, "err", err, "store", s.store.String())
}

func (s *Syncer) ok() { s.lastOK.Store(time.Now().Unix()) }

func (s *Syncer) writeKeys(pt []byte) error {
	return fsutil.WriteFileAtomic(s.keyFile, pt, 0o600, s.owner)
}

func (s *Syncer) fetch(ctx context.Context) ([]byte, error) {
	blob, err := s.store.Get(ctx)
	if err != nil {
		return nil, err
	}
	return Open(s.cfg.Secret, blob)
}

// Bootstrap runs before chronyd starts. Joining nodes adopt the cluster's keys
// so they can serve cookies issued elsewhere from their very first packet.
// A wrong secret is fatal; an unreachable store is not (the node still serves,
// and converges on the next poll).
func (s *Syncer) Bootstrap(ctx context.Context) error {
	_, statErr := os.Stat(s.keyFile)
	haveLocal := statErr == nil
	deadline := time.Now().Add(s.cfg.BootWait)

	for {
		pt, err := s.fetch(ctx)
		switch {
		case err == nil:
			s.ok()
			s.appliedHash = hash(pt)
			if s.cfg.Role == config.RoleFollower || !haveLocal {
				if err := s.writeKeys(pt); err != nil {
					return fmt.Errorf("install shared NTS keys: %w", err)
				}
				s.log.Info("adopted shared NTS keys", "store", s.store.String())
			}
			// A leader that still has its own local keys keeps them: it is the authority.
			return nil
		case errors.Is(err, ErrBadSecret):
			return err
		case errors.Is(err, ErrNotFound):
			if s.cfg.Role == config.RoleLeader {
				s.log.Info("no shared NTS keys yet; this leader will publish its own", "store", s.store.String())
				return nil
			}
			s.log.Info("waiting for the leader to publish NTS keys", "store", s.store.String())
		default:
			s.fail("cannot reach key store", err)
		}
		if haveLocal || time.Now().After(deadline) {
			s.log.Warn("starting without shared NTS keys; will converge on the next sync")
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// Run polls until ctx is cancelled.
func (s *Syncer) Run(ctx context.Context, ap Applier) {
	first := time.NewTimer(min(10*time.Second, s.cfg.Interval)) // give chronyd time to create its keys
	defer first.Stop()
	tick := time.NewTicker(s.cfg.Interval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-first.C:
		case <-tick.C:
		}
		if s.cfg.Role == config.RoleLeader {
			s.leaderTick(ctx)
		} else {
			s.followerTick(ctx, ap)
		}
	}
}

func (s *Syncer) leaderTick(ctx context.Context) {
	b, err := os.ReadFile(s.keyFile)
	if err != nil {
		if !os.IsNotExist(err) {
			s.fail("cannot read local NTS keys", err)
		}
		return
	}
	h := hash(b)
	if h == s.uploadedHash && time.Since(s.uploadedAt) < time.Hour {
		s.ok()
		return
	}
	blob, err := Seal(s.cfg.Secret, b)
	if err != nil {
		s.fail("cannot seal NTS keys", err)
		return
	}
	if err := s.store.Put(ctx, blob); err != nil {
		s.fail("cannot publish NTS keys", err)
		return
	}
	if h != s.uploadedHash {
		s.log.Info("published NTS keys", "store", s.store.String())
		s.uploads.Add(1)
	}
	s.uploadedHash, s.uploadedAt = h, time.Now()
	s.ok()
}

func (s *Syncer) followerTick(ctx context.Context, ap Applier) {
	pt, err := s.fetch(ctx)
	if errors.Is(err, ErrNotFound) {
		return // leader has not published yet
	}
	if err != nil {
		s.fail("cannot fetch shared NTS keys", err)
		return
	}
	s.ok()
	h := hash(pt)
	if h == s.appliedHash {
		return
	}
	// chronyd rewrites its key file on shutdown, so it must be stopped first.
	if err := ap.Do(ctx, func() error { return s.writeKeys(pt) }); err != nil {
		s.fail("cannot apply shared NTS keys", err)
		return
	}
	s.appliedHash = h
	s.applies.Add(1)
	s.log.Info("applied new shared NTS keys (chronyd restarted)")
}
