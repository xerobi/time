package keysync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/xerobi/time/internal/config"
	"github.com/xerobi/time/internal/fsutil"
)

// ErrNotFound is returned by Store.Get when nothing has been published yet.
var ErrNotFound = errors.New("not found")

const maxBlob = 1 << 20 // the real file is a few hundred bytes

// Store is a minimal blob store holding one object: the sealed key file.
type Store interface {
	Get(ctx context.Context) ([]byte, error)
	Put(ctx context.Context, blob []byte) error
	String() string
}

// NewStore builds the backend selected by cfg.
func NewStore(cfg config.Sync) (Store, error) {
	switch cfg.Backend {
	case config.SyncFile:
		return &FileStore{Path: cfg.Path}, nil
	case config.SyncS3:
		return NewS3Store(cfg.S3), nil
	}
	return nil, fmt.Errorf("unknown sync backend %q", cfg.Backend)
}

// FileStore keeps the blob in a file, e.g. on NFS or any shared/replicated volume.
type FileStore struct{ Path string }

func (f *FileStore) String() string { return "file:" + f.Path }

func (f *FileStore) Get(context.Context) ([]byte, error) {
	b, err := os.ReadFile(f.Path)
	if os.IsNotExist(err) {
		return nil, ErrNotFound
	}
	return b, err
}

func (f *FileStore) Put(_ context.Context, blob []byte) error {
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o750); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(f.Path, blob, 0o600, fsutil.Owner{})
}

// S3Store talks to any S3-compatible service (AWS S3, Cloudflare R2, MinIO,
// Backblaze B2, ...) using path-style URLs and Signature V4.
type S3Store struct {
	cfg    config.S3
	client *http.Client
	now    func() time.Time
}

// NewS3Store creates the S3 backend.
func NewS3Store(c config.S3) *S3Store {
	return &S3Store{cfg: c, client: &http.Client{Timeout: 20 * time.Second}, now: time.Now}
}

func (s *S3Store) objectURL() string {
	key := "nts-keys.bin"
	if s.cfg.Prefix != "" {
		key = s.cfg.Prefix + "/" + key
	}
	u, _ := url.Parse(s.cfg.Endpoint)
	u.Path = "/" + s.cfg.Bucket + "/" + key
	return u.String()
}

func (s *S3Store) String() string {
	u, _ := url.Parse(s.objectURL())
	return "s3:" + u.Host + u.Path
}

func (s *S3Store) do(ctx context.Context, method string, body []byte) (*http.Response, error) {
	var rdr io.Reader
	if body != nil {
		rdr = strings.NewReader(string(body))
	}
	req, err := http.NewRequestWithContext(ctx, method, s.objectURL(), rdr)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	payload := sha256Hex(body)
	req.Header.Set("X-Amz-Content-Sha256", payload)
	signV4(req, payload, s.cfg.AccessKey, s.cfg.SecretKey, s.cfg.Region, "s3", s.now())
	return s.client.Do(req)
}

func (s *S3Store) Get(ctx context.Context) ([]byte, error) {
	resp, err := s.do(ctx, http.MethodGet, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, ErrNotFound
	case resp.StatusCode != http.StatusOK:
		return nil, statusError("GET", resp)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxBlob))
}

func (s *S3Store) Put(ctx context.Context, blob []byte) error {
	resp, err := s.do(ctx, http.MethodPut, blob)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode/100 != 2 {
		return statusError("PUT", resp)
	}
	return nil
}

func statusError(op string, resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return fmt.Errorf("s3 %s: %s: %s", op, resp.Status, strings.TrimSpace(string(b)))
}
