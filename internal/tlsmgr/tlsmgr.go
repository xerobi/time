// Package tlsmgr validates the TLS certificate used for NTS-KE and installs it
// where chronyd (which has dropped privileges) can read it. It never installs a
// certificate that is expired, unparsable, mismatched or for the wrong host, so
// a bad renewal cannot take a running server down.
package tlsmgr

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xerobi/time/internal/fsutil"
)

// Bundle is a validated certificate chain and key.
type Bundle struct {
	Cert, Key []byte
	Hash      string
	NotAfter  time.Time
	Subject   string
}

// Manager loads, validates and installs the NTS-KE certificate.
type Manager struct {
	Hostname string
	CertSrc  string
	KeySrc   string
	DestCert string
	DestKey  string
	Dev      bool
	Owner    fsutil.Owner

	mu        sync.Mutex
	devBundle *Bundle
	installed atomic.Value // string hash
	notAfter  atomic.Int64
}

// Load reads and validates the configured certificate. In dev mode, when no
// certificate files exist, a self-signed one is generated (once per process).
func (m *Manager) Load() (*Bundle, error) {
	cert, certErr := os.ReadFile(m.CertSrc)
	key, keyErr := os.ReadFile(m.KeySrc)
	if certErr != nil || keyErr != nil {
		if m.Dev && os.IsNotExist(certErr) && os.IsNotExist(keyErr) {
			return m.selfSigned()
		}
		return nil, fmt.Errorf("cannot read certificate (%s) / key (%s): %w", m.CertSrc, m.KeySrc, errors.Join(certErr, keyErr))
	}
	return m.validate(cert, key)
}

func (m *Manager) validate(cert, key []byte) (*Bundle, error) {
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		return nil, fmt.Errorf("certificate and key do not form a valid pair: %w", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, fmt.Errorf("parse certificate: %w", err)
	}
	if time.Now().After(leaf.NotAfter) {
		return nil, fmt.Errorf("certificate expired on %s", leaf.NotAfter.UTC().Format(time.RFC3339))
	}
	if err := leaf.VerifyHostname(m.Hostname); err != nil {
		return nil, fmt.Errorf("certificate is not valid for TIME_HOSTNAME=%s: %w", m.Hostname, err)
	}
	sum := sha256.Sum256(append(append([]byte{}, cert...), key...))
	return &Bundle{
		Cert: cert, Key: key,
		Hash:     hex.EncodeToString(sum[:]),
		NotAfter: leaf.NotAfter,
		Subject:  leaf.Subject.CommonName,
	}, nil
}

// Changed reports whether b differs from the installed certificate.
func (m *Manager) Changed(b *Bundle) bool {
	h, _ := m.installed.Load().(string)
	return h != b.Hash
}

// NotAfter returns the expiry of the installed certificate (zero if none).
func (m *Manager) NotAfter() time.Time {
	if v := m.notAfter.Load(); v != 0 {
		return time.Unix(v, 0)
	}
	return time.Time{}
}

// Install writes b to the destination paths readable by chronyd.
func (m *Manager) Install(b *Bundle) error {
	// Owned by root, readable by chronyd's group: the unprivileged daemon can
	// read the key but can never modify it.
	ro := fsutil.Owner{Valid: m.Owner.Valid, UID: 0, GID: m.Owner.GID}
	if err := fsutil.MkdirOwned(filepath.Dir(m.DestCert), 0o750, ro); err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(m.DestCert, b.Cert, 0o644, ro); err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(m.DestKey, b.Key, 0o640, ro); err != nil {
		return err
	}
	m.installed.Store(b.Hash)
	m.notAfter.Store(b.NotAfter.Unix())
	return nil
}

func (m *Manager) selfSigned() (*Bundle, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.devBundle != nil {
		return m.devBundle, nil
	}
	cert, key, err := GenerateSelfSigned(m.Hostname, 365*24*time.Hour)
	if err != nil {
		return nil, err
	}
	b, err := m.validate(cert, key)
	if err != nil {
		return nil, err
	}
	m.devBundle = b
	return b, nil
}

// GenerateSelfSigned creates an ECDSA P-256 certificate for host. For testing only.
func GenerateSelfSigned(host string, validity time.Duration) (certPEM, keyPEM []byte, err error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return nil, nil, err
	}
	tpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: host, Organization: []string{"xerobi/time dev (self-signed)"}},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(validity),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if ip := net.ParseIP(host); ip != nil {
		tpl.IPAddresses = []net.IP{ip}
	} else {
		tpl.DNSNames = []string{host}
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return nil, nil, err
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM, nil
}
