// Package config loads and validates all runtime configuration from TIME_*
// environment variables. Every value that ends up in the generated chrony.conf
// is strictly validated here, so a bad variable can never inject directives.
package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Clock modes.
const (
	ClockServeOnly   = "serve-only" // chronyd -x: never touches the kernel clock
	ClockDiscipline  = "discipline" // chronyd steers the kernel clock (needs CAP_SYS_TIME)
	SyncNone         = "none"
	SyncFile         = "file"
	SyncS3           = "s3"
	RoleLeader       = "leader"
	RoleFollower     = "follower"
	DefaultRunDir    = "/run/xerobi-time"
	DefaultStateDir  = "/var/lib/chrony"
	defaultRateLimit = "interval 1 burst 16 leak 2"
	defaultNTSLimit  = "interval 3 burst 16 leak 2"
)

// DefaultUpstreamNTS are public, independently operated NTS servers.
var DefaultUpstreamNTS = []string{
	"time.cloudflare.com",
	"nts.netnod.se",
	"ptbtime1.ptb.de",
	"ptbtime2.ptb.de",
}

type S3 struct {
	Endpoint, Bucket, Region, AccessKey, SecretKey, Prefix string
}

type Sync struct {
	Backend  string
	Role     string
	Secret   string
	Path     string
	Interval time.Duration
	BootWait time.Duration
	S3       S3
}

type Config struct {
	Hostname string
	Dev      bool
	CertFile string
	KeyFile  string

	UpstreamNTS []string
	UpstreamNTP []string
	MinSources  int
	ClockMode   string

	Allow        []string // "all" or CIDRs/IPs
	RateLimit    string
	NTSRateLimit string
	NTSNTPServer string
	NTPPort      int
	NTSPort      int
	IPVersion    string // auto|4|6
	SCFilter     bool

	CertCheck   time.Duration
	MetricsAddr string
	ExtraConf   string
	LogLevel    string
	LogFormat   string
	ChronyUser  string
	RunDir      string
	StateDir    string

	Sync Sync
}

var (
	hostRe  = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.:-]*[A-Za-z0-9])?$`)
	limitRe = regexp.MustCompile(`^(interval|burst|leak|[-0-9 ])+$`)
	pathRe  = regexp.MustCompile(`^[A-Za-z0-9._/-]*$`)
)

type loader struct {
	get  func(string) string
	errs []error
}

func (l *loader) errf(format string, a ...any) { l.errs = append(l.errs, fmt.Errorf(format, a...)) }

func (l *loader) str(key, def string) string {
	if v := strings.TrimSpace(l.get(key)); v != "" {
		return v
	}
	return def
}

// secret reads KEY, or the contents of the file named by KEY_FILE (Docker/K8s secrets).
func (l *loader) secret(key string) string {
	if p := strings.TrimSpace(l.get(key + "_FILE")); p != "" {
		b, err := os.ReadFile(p)
		if err != nil {
			l.errf("%s_FILE: %v", key, err)
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	return strings.TrimSpace(l.get(key))
}

func (l *loader) list(key string, def []string) []string {
	v := strings.TrimSpace(l.get(key))
	if v == "" {
		return def
	}
	var out []string
	for _, p := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == ';' }) {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (l *loader) integer(key string, def, lo, hi int) int {
	v := strings.TrimSpace(l.get(key))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		l.errf("%s: %q is not an integer in [%d, %d]", key, v, lo, hi)
		return def
	}
	return n
}

func (l *loader) boolean(key string, def bool) bool {
	v := strings.ToLower(strings.TrimSpace(l.get(key)))
	switch v {
	case "":
		return def
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	}
	l.errf("%s: %q is not a boolean", key, v)
	return def
}

func (l *loader) duration(key string, def time.Duration) time.Duration {
	v := strings.TrimSpace(l.get(key))
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		l.errf("%s: %q is not a valid duration (e.g. 5m, 30s)", key, v)
		return def
	}
	return d
}

func (l *loader) oneOf(key, def string, allowed ...string) string {
	v := strings.ToLower(l.str(key, def))
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	l.errf("%s: %q must be one of %s", key, v, strings.Join(allowed, ", "))
	return def
}

// Load reads configuration using get (normally os.Getenv).
func Load(get func(string) string) (*Config, error) {
	l := &loader{get: get}
	c := &Config{
		Hostname:     l.str("TIME_HOSTNAME", ""),
		Dev:          l.boolean("TIME_DEV", false),
		CertFile:     l.str("TIME_CERT_FILE", "/certs/fullchain.pem"),
		KeyFile:      l.str("TIME_KEY_FILE", "/certs/privkey.pem"),
		UpstreamNTS:  l.list("TIME_UPSTREAM_NTS", DefaultUpstreamNTS),
		UpstreamNTP:  l.list("TIME_UPSTREAM_NTP", nil),
		ClockMode:    l.oneOf("TIME_CLOCK_MODE", ClockServeOnly, ClockServeOnly, ClockDiscipline),
		Allow:        l.list("TIME_ALLOW", []string{"all"}),
		RateLimit:    l.str("TIME_RATE_LIMIT", defaultRateLimit),
		NTSRateLimit: l.str("TIME_NTS_RATE_LIMIT", defaultNTSLimit),
		NTSNTPServer: l.str("TIME_NTS_NTP_SERVER", ""),
		NTPPort:      l.integer("TIME_NTP_PORT", 123, 1, 65535),
		NTSPort:      l.integer("TIME_NTS_PORT", 4460, 1, 65535),
		IPVersion:    l.oneOf("TIME_IP_VERSION", "auto", "auto", "4", "6"),
		SCFilter:     l.boolean("TIME_SCFILTER", true),
		CertCheck:    l.duration("TIME_CERT_CHECK_INTERVAL", time.Minute),
		MetricsAddr:  l.str("TIME_METRICS_ADDR", "127.0.0.1:9123"),
		ExtraConf:    l.str("TIME_EXTRA_CONF", ""),
		LogLevel:     l.oneOf("TIME_LOG_LEVEL", "info", "debug", "info", "warn", "error"),
		LogFormat:    l.oneOf("TIME_LOG_FORMAT", "text", "text", "json"),
		ChronyUser:   l.str("TIME_CHRONY_USER", ""),
		RunDir:       l.str("TIME_RUN_DIR", DefaultRunDir),
		StateDir:     l.str("TIME_STATE_DIR", DefaultStateDir),
	}
	if strings.EqualFold(c.MetricsAddr, "off") {
		c.MetricsAddr = ""
	}

	total := len(c.UpstreamNTS) + len(c.UpstreamNTP)
	def := 2
	if total < 2 {
		def = 1
	}
	c.MinSources = l.integer("TIME_MIN_SOURCES", def, 1, 16)

	c.Sync = Sync{
		Backend:  l.oneOf("TIME_SYNC_BACKEND", SyncNone, SyncNone, SyncFile, SyncS3),
		Role:     l.oneOf("TIME_SYNC_ROLE", RoleFollower, RoleLeader, RoleFollower),
		Secret:   l.secret("TIME_SYNC_SECRET"),
		Path:     l.str("TIME_SYNC_PATH", ""),
		Interval: l.duration("TIME_SYNC_INTERVAL", time.Minute),
		BootWait: l.duration("TIME_SYNC_BOOT_WAIT", 30*time.Second),
		S3: S3{
			Endpoint:  strings.TrimRight(l.str("TIME_S3_ENDPOINT", ""), "/"),
			Bucket:    l.str("TIME_S3_BUCKET", ""),
			Region:    l.str("TIME_S3_REGION", "auto"),
			AccessKey: l.secret("TIME_S3_ACCESS_KEY"),
			SecretKey: l.secret("TIME_S3_SECRET_KEY"),
			Prefix:    strings.Trim(l.str("TIME_S3_PREFIX", "xerobi-time"), "/"),
		},
	}

	c.validate(l)
	if len(l.errs) > 0 {
		return nil, errors.Join(l.errs...)
	}
	return c, nil
}

func (c *Config) validate(l *loader) {
	if c.Hostname == "" {
		if c.Dev {
			c.Hostname = "localhost"
		} else {
			l.errf("TIME_HOSTNAME is required: the public name clients use, e.g. time.example.com (or set TIME_DEV=true to try things out)")
		}
	}
	if c.Hostname != "" && !hostRe.MatchString(c.Hostname) {
		l.errf("TIME_HOSTNAME: %q is not a valid host name", c.Hostname)
	}
	if c.NTSNTPServer != "" && !hostRe.MatchString(c.NTSNTPServer) {
		l.errf("TIME_NTS_NTP_SERVER: %q is not a valid host name", c.NTSNTPServer)
	}
	for _, h := range append(append([]string{}, c.UpstreamNTS...), c.UpstreamNTP...) {
		if !hostRe.MatchString(h) {
			l.errf("upstream %q is not a valid host name or address", h)
		}
	}
	if len(c.UpstreamNTS)+len(c.UpstreamNTP) == 0 {
		l.errf("at least one upstream source is required (TIME_UPSTREAM_NTS / TIME_UPSTREAM_NTP)")
	}
	if c.MinSources > len(c.UpstreamNTS)+len(c.UpstreamNTP) {
		l.errf("TIME_MIN_SOURCES (%d) exceeds the number of configured upstreams (%d)", c.MinSources, len(c.UpstreamNTS)+len(c.UpstreamNTP))
	}
	for _, a := range c.Allow {
		if strings.EqualFold(a, "all") {
			continue
		}
		if _, _, err := net.ParseCIDR(a); err == nil {
			continue
		}
		if net.ParseIP(a) != nil {
			continue
		}
		l.errf("TIME_ALLOW: %q is neither \"all\", an IP nor a CIDR", a)
	}
	if !limitRe.MatchString(c.RateLimit) {
		l.errf("TIME_RATE_LIMIT: %q must look like \"interval 1 burst 16 leak 2\"", c.RateLimit)
	}
	if !limitRe.MatchString(c.NTSRateLimit) {
		l.errf("TIME_NTS_RATE_LIMIT: %q must look like \"interval 3 burst 16 leak 2\"", c.NTSRateLimit)
	}
	if c.NTPPort == c.NTSPort {
		l.errf("TIME_NTP_PORT and TIME_NTS_PORT must differ")
	}
	for k, v := range map[string]string{"TIME_CERT_FILE": c.CertFile, "TIME_KEY_FILE": c.KeyFile} {
		if strings.ContainsAny(v, "\n\r") {
			l.errf("%s contains a line break", k)
		}
	}

	s := c.Sync
	if s.Backend == SyncNone {
		return
	}
	if len(s.Secret) < 24 {
		l.errf("TIME_SYNC_SECRET must be at least 24 characters when key sync is enabled (generate one with: docker run --rm xerobi/time genkey)")
	}
	switch s.Backend {
	case SyncFile:
		if s.Path == "" {
			l.errf("TIME_SYNC_PATH is required for TIME_SYNC_BACKEND=file")
		}
	case SyncS3:
		for k, v := range map[string]string{
			"TIME_S3_ENDPOINT": s.S3.Endpoint, "TIME_S3_BUCKET": s.S3.Bucket,
			"TIME_S3_ACCESS_KEY": s.S3.AccessKey, "TIME_S3_SECRET_KEY": s.S3.SecretKey,
		} {
			if v == "" {
				l.errf("%s is required for TIME_SYNC_BACKEND=s3", k)
			}
		}
		if s.S3.Endpoint != "" && !strings.HasPrefix(s.S3.Endpoint, "https://") && !strings.HasPrefix(s.S3.Endpoint, "http://") {
			l.errf("TIME_S3_ENDPOINT must start with https:// (or http:// for local testing)")
		}
		if !pathRe.MatchString(s.S3.Prefix) || !pathRe.MatchString(s.S3.Bucket) {
			l.errf("TIME_S3_BUCKET/TIME_S3_PREFIX may only contain letters, digits, '.', '_', '-' and '/'")
		}
	}
	if s.Interval < time.Second {
		l.errf("TIME_SYNC_INTERVAL must be at least 1s")
	}
}
