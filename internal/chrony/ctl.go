package chrony

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Ctl queries chronyd through chronyc over the unix command socket.
type Ctl struct {
	Bin    string // chronyc binary, default "chronyc"
	Socket string
}

func (c Ctl) run(ctx context.Context, args ...string) ([][]string, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	bin := c.Bin
	if bin == "" {
		bin = "chronyc"
	}
	full := append([]string{"-h", c.Socket, "-c"}, args...)
	out, err := exec.CommandContext(ctx, bin, full...).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && len(ee.Stderr) > 0 {
			return nil, fmt.Errorf("chronyc %s: %s", args[0], strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, fmt.Errorf("chronyc %s: %w", args[0], err)
	}
	r := csv.NewReader(strings.NewReader(string(out)))
	r.FieldsPerRecord = -1
	return r.ReadAll()
}

// Tracking is the parsed output of "chronyc -c tracking".
type Tracking struct {
	RefID          string
	Stratum        int
	SystemOffset   float64 // seconds, signed: positive means system clock is ahead of NTP time
	LastOffset     float64
	RMSOffset      float64
	FrequencyPPM   float64
	SkewPPM        float64
	RootDelay      float64
	RootDispersion float64
	Leap           string
}

// Synchronised reports whether chronyd currently has a usable time reference.
func (t Tracking) Synchronised() bool {
	return t.Stratum >= 1 && t.Stratum < 16 && !strings.EqualFold(t.Leap, "Not synchronised")
}

func f(s string) float64 { v, _ := strconv.ParseFloat(s, 64); return v }

// Tracking returns the current tracking state.
func (c Ctl) Tracking(ctx context.Context) (Tracking, error) {
	rows, err := c.run(ctx, "tracking")
	if err != nil {
		return Tracking{}, err
	}
	if len(rows) == 0 || len(rows[0]) < 14 {
		return Tracking{}, errors.New("unexpected chronyc tracking output")
	}
	r := rows[0]
	st, _ := strconv.Atoi(r[2])
	return Tracking{
		RefID: r[0], Stratum: st,
		SystemOffset: f(r[4]), LastOffset: f(r[5]), RMSOffset: f(r[6]),
		FrequencyPPM: f(r[7]), SkewPPM: f(r[9]),
		RootDelay: f(r[10]), RootDispersion: f(r[11]),
		Leap: r[13],
	}, nil
}

// ServerStats are cumulative counters since chronyd started.
type ServerStats struct {
	NTPReceived, NTPDropped         uint64
	NTSKEAccepted, NTSKEDropped     uint64
	AuthenticatedNTP                uint64
	CommandReceived, CommandDropped uint64
}

// ServerStats returns serving counters.
func (c Ctl) ServerStats(ctx context.Context) (ServerStats, error) {
	rows, err := c.run(ctx, "serverstats")
	if err != nil {
		return ServerStats{}, err
	}
	if len(rows) == 0 || len(rows[0]) < 8 {
		return ServerStats{}, errors.New("unexpected chronyc serverstats output")
	}
	u := func(i int) uint64 { v, _ := strconv.ParseUint(rows[0][i], 10, 64); return v }
	return ServerStats{
		NTPReceived: u(0), NTPDropped: u(1),
		CommandReceived: u(2), CommandDropped: u(3),
		NTSKEAccepted: u(5), NTSKEDropped: u(6),
		AuthenticatedNTP: u(7),
	}, nil
}

// SourceCounts maps selection state (selected, combined, ...) to a count, plus total/reachable.
type SourceCounts struct {
	Total, Reachable, Selected, Combined int
}

// Sources summarises "chronyc -c sources".
func (c Ctl) Sources(ctx context.Context) (SourceCounts, error) {
	rows, err := c.run(ctx, "sources")
	if err != nil {
		return SourceCounts{}, err
	}
	var s SourceCounts
	for _, r := range rows {
		if len(r) < 6 {
			continue
		}
		s.Total++
		if reach, _ := strconv.Atoi(r[5]); reach != 0 {
			s.Reachable++
		}
		switch r[1] {
		case "*":
			s.Selected++
		case "+":
			s.Combined++
		}
	}
	return s, nil
}
