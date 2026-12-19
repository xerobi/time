package chrony

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"os/exec"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// Daemon supervises a single chronyd process: it restarts it if it crashes and
// lets other components run a function while chronyd is stopped (needed to swap
// NTS key files safely, because chronyd rewrites them on shutdown).
type Daemon struct {
	Bin  string
	Args []string
	Log  *slog.Logger

	reqs     chan request
	running  atomic.Bool
	restarts atomic.Int64
}

type request struct {
	fn   func() error
	done chan error
}

// NewDaemon creates a supervisor for bin with args.
func NewDaemon(bin string, args []string, log *slog.Logger) *Daemon {
	return &Daemon{Bin: bin, Args: args, Log: log, reqs: make(chan request)}
}

// Running reports whether the chronyd process is currently alive.
func (d *Daemon) Running() bool { return d.running.Load() }

// Restarts returns how many times chronyd was (re)started after the first start.
func (d *Daemon) Restarts() int64 { return d.restarts.Load() }

// Do stops chronyd, runs fn, then starts chronyd again. It blocks until fn has
// returned. chronyd is restarted even if fn fails.
func (d *Daemon) Do(ctx context.Context, fn func() error) error {
	r := request{fn: fn, done: make(chan error, 1)}
	select {
	case d.reqs <- r:
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case err := <-r.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Run starts chronyd and keeps it running until ctx is cancelled.
func (d *Daemon) Run(ctx context.Context) error {
	backoff := time.Second
	first := true
	for {
		if ctx.Err() != nil {
			return nil
		}
		cmd, exited, err := d.spawn()
		started := time.Now()
		if !first {
			d.restarts.Add(1)
		}
		first = false

		if err != nil {
			d.Log.Error("cannot start chronyd", "err", err, "retry_in", backoff)
		} else {
			select {
			case <-ctx.Done():
				d.stop(cmd, exited)
				return nil
			case r := <-d.reqs:
				d.stop(cmd, exited)
				r.done <- r.fn()
				backoff = time.Second
				continue
			case werr := <-exited:
				d.running.Store(false)
				d.Log.Error("chronyd exited unexpectedly", "err", werr, "uptime", time.Since(started).Round(time.Second))
				if time.Since(started) > 30*time.Second {
					backoff = time.Second
				}
			}
		}

		// Back off before restarting, but still serve Do() requests meanwhile.
		t := time.NewTimer(backoff)
	wait:
		for {
			select {
			case <-ctx.Done():
				t.Stop()
				return nil
			case r := <-d.reqs:
				r.done <- r.fn()
			case <-t.C:
				break wait
			}
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func (d *Daemon) spawn() (*exec.Cmd, chan error, error) {
	// Deliberately not tied to a context: shutdown is graceful (SIGTERM via stop), never an abrupt kill.
	cmd := exec.CommandContext(context.Background(), d.Bin, d.Args...)
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	// chronyd's helper processes may keep the pipe open briefly after the main
	// process exits; never let that block shutdown.
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		return nil, nil, err
	}
	d.running.Store(true)
	d.Log.Info("chronyd started", "pid", cmd.Process.Pid)

	go d.pipeLogs(pr)
	exited := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		_ = pw.Close()
		exited <- err
	}()
	return cmd, exited, nil
}

func (d *Daemon) stop(cmd *exec.Cmd, exited chan error) {
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		d.Log.Error("cannot signal chronyd (is CAP_KILL dropped? add --cap-add KILL)", "err", err)
	}
	select {
	case err := <-exited:
		d.Log.Debug("chronyd exited", "err", err)
	case <-time.After(10 * time.Second):
		d.Log.Warn("chronyd did not stop in time, killing")
		_ = cmd.Process.Kill()
		select {
		case err := <-exited:
			d.Log.Debug("chronyd killed", "err", err)
		case <-time.After(5 * time.Second):
			d.Log.Error("chronyd could not be stopped")
		}
	}
	d.running.Store(false)
	d.Log.Info("chronyd stopped")
}

// pipeLogs forwards chronyd's output to slog, stripping its own timestamp.
func (d *Daemon) pipeLogs(r io.Reader) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if i := strings.IndexByte(line, ' '); i > 0 && len(line) > 20 && line[4] == '-' && strings.HasSuffix(line[:i], "Z") {
			line = line[i+1:]
		}
		l := strings.ToLower(line)
		switch {
		case strings.Contains(l, "fatal"), strings.Contains(l, "could not"), strings.Contains(l, "can't"), strings.Contains(l, "failed"):
			d.Log.Warn(line, "src", "chronyd")
		default:
			d.Log.Info(line, "src", "chronyd")
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) {
		d.Log.Debug("chronyd log pipe closed", "err", err)
	}
}

// Preflight validates a rendered config with "chronyd -p" before the real start.
func Preflight(bin string, args []string) error {
	// -p prints the parsed configuration and exits; it fails on syntax errors.
	var pre []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-f":
			pre = append(pre, "-f", args[i+1])
			i++
		case "-4", "-6":
			pre = append(pre, args[i])
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, append(pre, "-p")...).CombinedOutput()
	if err != nil {
		return errors.New(strings.TrimSpace(string(out)))
	}
	return nil
}
