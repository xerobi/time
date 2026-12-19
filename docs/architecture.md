# Architecture and design notes

## Shape

```
tini (PID 1)
└── timed  (Go supervisor, stdlib only)
    ├── renders chrony.conf from TIME_* (validated)  → chronyd -p preflight
    ├── tlsmgr   validate + install cert, hot-reload on change
    ├── keysync  leader/follower sharing of NTS cookie keys
    ├── metrics  /metrics, /healthz (reads chronyd via its unix socket)
    └── chronyd  (child, drops to _chrony, seccomp filter)
```

chrony does everything time-related. The Go program exists for what chrony cannot do in a cluster: configuration from environment, certificate lifecycle, key distribution, health and metrics.

## Facts the design rests on (verified against chronyd 4.5)

- chronyd reads `ntsservercert`/`ntsserverkey` **only at start**. `chronyc rekey` and SIGHUP do not reload them. So a renewed certificate means stop → install → start (under a second).
- chronyd stores its server cookie keys in `<ntsdumpdir>/ntskeys` and **rewrites that file on shutdown**. Swapping the file while chronyd runs is therefore useless, and writing it just before a stop is overwritten. The only safe order is stop → write → start, which is what `Daemon.Do` provides.
- Followers must not rotate on their own, otherwise they diverge from the leader: `ntsrotate` is set to a year on followers.
- The key file is treated as an opaque blob. Followers track the hash of the last *remote* value they applied, not the hash of their local file, because chronyd re-serialises the file on exit and comparing against it would cause a restart loop.
- With `-x`, chronyd tracks and corrects for its own offset without steering the host clock, which makes unprivileged `serve-only` mode possible.
- A root process without `CAP_KILL` cannot signal the unprivileged chronyd, and without `CAP_DAC_OVERRIDE` cannot write into directories owned by it. The layout accounts for both: the pidfile lives in a root-owned directory, and `CAP_KILL` is in the documented capability set.

## Decisions

- **Debian base, not Alpine.** Debian's chrony is built with NTS, seccomp filter and privilege drop, and tested with that combination. glibc avoids musl surprises. The image stays small enough, and `tini` is available as init.
- **No third-party Go dependencies.** SigV4 signing, AES-GCM sealing, TLS validation and the supervisor are small and covered by tests (including AWS's published SigV4 test vector). A dependency-free build keeps the supply chain auditable.
- **Defaults that fail safe.** Invalid config stops start-up. Only NTS-authenticated upstreams may steer the clock. A bad certificate renewal is ignored, not installed. A wrong sync secret is fatal.
- **End-to-end encrypted key sharing.** The bucket is untrusted storage. Followers authenticate the blob (GCM) before touching chronyd.
- **Static leader.** Automatic election needs a consensus system and adds more failure modes than it removes for a service whose keys are valid for weeks. Promotion is one variable.
- **Certificates through an ACME client of your choice.** The examples use lego with DNS-01. Built-in ACME is on the roadmap.

## Testing

- Unit tests: config validation (including config-injection attempts), conf rendering (and acceptance by a real `chronyd -p`), AEAD sealing, SigV4 vector, S3 store against a fake server, leader/follower protocol including the no-restart-loop case, certificate validation, process supervision.
- End-to-end (manual, scripted in `scripts/`): real chronyd as NTS server, NTS-KE handshake and certificate hot-reload, rejection of a wrong-host certificate, two-node key sync with live key replacement, shutdown under `--cap-drop ALL` plus the documented capabilities.
- CI additionally builds the image and runs `scripts/smoke.sh` with hardened flags, then scans with Trivy.
