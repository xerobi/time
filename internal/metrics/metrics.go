// Package metrics serves Prometheus metrics and health endpoints.
package metrics

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/xerobi/time/internal/chrony"
	"github.com/xerobi/time/internal/keysync"
	"github.com/xerobi/time/internal/version"
)

// Source is everything the exporter reads from.
type Source struct {
	Ctl      chrony.Ctl
	Daemon   *chrony.Daemon
	CertExp  func() time.Time
	Sync     func() (keysync.Stats, bool) // ok=false when key sync is disabled
	Hostname string
}

// Health evaluates readiness: chronyd alive, synchronised, certificate valid.
func (s *Source) Health(ctx context.Context) (bool, []string) {
	var problems []string
	if s.Daemon != nil && !s.Daemon.Running() {
		problems = append(problems, "chronyd is not running")
	}
	t, err := s.Ctl.Tracking(ctx)
	switch {
	case err != nil:
		problems = append(problems, err.Error())
	case !t.Synchronised():
		problems = append(problems, fmt.Sprintf("not synchronised (stratum %d, leap status %q)", t.Stratum, t.Leap))
	}
	if exp := s.CertExp(); !exp.IsZero() && time.Now().After(exp) {
		problems = append(problems, "TLS certificate expired")
	}
	return len(problems) == 0, problems
}

// Handler returns the HTTP handler.
func (s *Source) Handler() http.Handler {
	mux := http.NewServeMux()
	health := func(w http.ResponseWriter, r *http.Request) {
		ok, problems := s.Health(r.Context())
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if !ok {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprintln(w, "unhealthy: "+strings.Join(problems, "; "))
			return
		}
		_, _ = fmt.Fprintln(w, "ok")
	}
	mux.HandleFunc("GET /healthz", health)
	mux.HandleFunc("GET /readyz", health)
	mux.HandleFunc("GET /metrics", s.serveMetrics)
	return mux
}

// Serve runs the HTTP server until ctx is cancelled.
func (s *Source) Serve(ctx context.Context, addr string) error {
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 15 * time.Second}
	go func() {
		<-ctx.Done()
		sh, c := context.WithTimeout(context.Background(), 3*time.Second)
		defer c()
		_ = srv.Shutdown(sh)
	}()
	if err := srv.Serve(ln); err != http.ErrServerClosed {
		return err
	}
	return nil
}

type writer struct{ w io.Writer }

func (m writer) metric(name, typ, help string, labels string, v float64) {
	_, _ = fmt.Fprintf(m.w, "# HELP %s %s\n# TYPE %s %s\n%s%s %g\n", name, help, name, typ, name, labels, v)
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func (s *Source) serveMetrics(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	m := writer{w}

	m.metric("xerobi_time_build_info", "gauge", "Build information.",
		fmt.Sprintf(`{version=%q,commit=%q,hostname=%q}`, version.Version, version.Commit, s.Hostname), 1)
	if s.Daemon != nil {
		m.metric("xerobi_time_chronyd_up", "gauge", "1 if the chronyd process is running.", "", b2f(s.Daemon.Running()))
		m.metric("xerobi_time_chronyd_restarts_total", "counter", "chronyd restarts since the supervisor started.", "", float64(s.Daemon.Restarts()))
	}

	if t, err := s.Ctl.Tracking(ctx); err == nil {
		m.metric("xerobi_time_synchronised", "gauge", "1 if chronyd has a usable time reference.", "", b2f(t.Synchronised()))
		m.metric("xerobi_time_stratum", "gauge", "Current stratum of this server.", "", float64(t.Stratum))
		m.metric("xerobi_time_system_offset_seconds", "gauge", "Offset of the system clock from NTP time (positive = clock ahead).", "", t.SystemOffset)
		m.metric("xerobi_time_last_offset_seconds", "gauge", "Offset measured at the last clock update.", "", t.LastOffset)
		m.metric("xerobi_time_rms_offset_seconds", "gauge", "Long-term RMS of the offset.", "", t.RMSOffset)
		m.metric("xerobi_time_frequency_ppm", "gauge", "Clock frequency error versus true time.", "", t.FrequencyPPM)
		m.metric("xerobi_time_skew_ppm", "gauge", "Estimated error bound on the frequency.", "", t.SkewPPM)
		m.metric("xerobi_time_root_delay_seconds", "gauge", "Network path delay to the stratum-1 reference.", "", t.RootDelay)
		m.metric("xerobi_time_root_dispersion_seconds", "gauge", "Accumulated dispersion to the stratum-1 reference.", "", t.RootDispersion)
	} else {
		m.metric("xerobi_time_synchronised", "gauge", "1 if chronyd has a usable time reference.", "", 0)
	}

	if src, err := s.Ctl.Sources(ctx); err == nil {
		m.metric("xerobi_time_sources", "gauge", "Configured upstream sources.", "", float64(src.Total))
		m.metric("xerobi_time_sources_reachable", "gauge", "Upstream sources that answered recently.", "", float64(src.Reachable))
		m.metric("xerobi_time_sources_selected", "gauge", "Upstream sources currently used (selected or combined).", "", float64(src.Selected+src.Combined))
	}

	if st, err := s.Ctl.ServerStats(ctx); err == nil {
		m.metric("xerobi_time_ntp_packets_received_total", "counter", "NTP requests received.", "", float64(st.NTPReceived))
		m.metric("xerobi_time_ntp_packets_dropped_total", "counter", "NTP requests dropped (rate limited or not allowed).", "", float64(st.NTPDropped))
		m.metric("xerobi_time_ntp_authenticated_packets_total", "counter", "NTP requests that carried a valid NTS authenticator.", "", float64(st.AuthenticatedNTP))
		m.metric("xerobi_time_nts_ke_connections_accepted_total", "counter", "NTS-KE sessions accepted.", "", float64(st.NTSKEAccepted))
		m.metric("xerobi_time_nts_ke_connections_dropped_total", "counter", "NTS-KE connections dropped.", "", float64(st.NTSKEDropped))
	}

	if exp := s.CertExp(); !exp.IsZero() {
		m.metric("xerobi_time_tls_cert_expiry_timestamp_seconds", "gauge", "Expiry of the installed NTS-KE certificate (unix time).", "", float64(exp.Unix()))
	}
	if s.Sync != nil {
		if st, ok := s.Sync(); ok {
			m.metric("xerobi_time_keysync_role", "gauge", "Key sync role of this node.", fmt.Sprintf(`{role=%q}`, st.Role), 1)
			m.metric("xerobi_time_keysync_last_success_timestamp_seconds", "gauge", "Last successful key store round trip (unix time).", "", float64(st.LastSuccess.Unix()))
			m.metric("xerobi_time_keysync_errors_total", "counter", "Key sync failures.", "", float64(st.Errors))
			m.metric("xerobi_time_keysync_applies_total", "counter", "Times new shared keys were applied (follower).", "", float64(st.Applies))
			m.metric("xerobi_time_keysync_uploads_total", "counter", "Times new keys were published (leader).", "", float64(st.Uploads))
		}
	}
}
