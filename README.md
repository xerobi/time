# xerobi/time

**A production-grade NTP + NTS server in one container.** Built on [chrony](https://chrony-project.org), supervised by a small dependency-free Go program, and designed to run as a multi-region cluster behind a single hostname such as `time.xerobi.com`.

```bash
docker pull xerobi/time            # Docker Hub
docker pull ghcr.io/xerobi/time    # GitHub Container Registry
```

[NTS](https://www.rfc-editor.org/rfc/rfc8915) (Network Time Security) authenticates time over the network, so a man-in-the-middle can no longer silently shift your clocks. Very few public servers offer it. This image makes running one boring.

## Why this image

- **Zero-friction start.** One variable (`TIME_HOSTNAME`) plus a certificate. Everything else has safe defaults. `TIME_DEV=true` gives you a working server in one command with a throwaway certificate.
- **Real clustering.** NTS cookies are encrypted with per-server keys, so a client that fetches cookies from node A cannot use them on node B, unless the nodes share keys. This image shares them across regions through any S3-compatible bucket (Cloudflare R2, S3, MinIO...) or a shared file, **end-to-end encrypted** so the bucket needs no trust. See [docs/cluster.md](docs/cluster.md).
- **Hardened by default.** chronyd runs unprivileged with its seccomp filter on, no network command port, a read-only-rootfs-friendly layout, and works with `--cap-drop ALL`. The generated chrony config only accepts **authenticated (NTS) upstreams** unless you opt out.
- **Safe operations.** Certificates are validated before use and hot-reloaded when they renew; a bad renewal is ignored instead of taking the server down. Built-in Prometheus metrics and a real health check (it is only "healthy" when synchronised).
- **Small, auditable, supply-chain friendly.** The supervisor uses only the Go standard library (no `go.sum`). Images are multi-arch (amd64, arm64, armv7), scanned, signed with cosign, and ship SBOM and provenance attestations.

## Quick start

### Try it (30 seconds)

```bash
docker run --rm -p 11123:123/udp -p 14460:4460 \
  -e TIME_DEV=true xerobi/time
```

This serves NTP on UDP 11123 and NTS-KE on TCP 14460 with a self-signed certificate. Real NTS clients will (rightly) reject it; it is for kicking the tyres only.

### Run it for real

You need a public hostname pointing at the machine and a certificate for it ([how certificates work, and how to get one](docs/certificates.md)). The `docker-compose` example in [deploy/single-node](deploy/single-node) obtains and renews a Let's Encrypt certificate for you (DNS-01, so no inbound HTTP needed):

```bash
cd deploy/single-node && cp .env.example .env   # fill in hostname + DNS provider token
docker compose up -d
```

Already have a certificate (certbot, your own CA)? Mount it:

```bash
docker run -d --name time --restart unless-stopped \
  -p 123:123/udp -p 4460:4460/tcp \
  -e TIME_HOSTNAME=time.example.com \
  -e TIME_CERT_FILE=/etc/letsencrypt/live/time.example.com/fullchain.pem \
  -e TIME_KEY_FILE=/etc/letsencrypt/live/time.example.com/privkey.pem \
  -v /etc/letsencrypt:/etc/letsencrypt:ro \
  -v chrony-state:/var/lib/chrony \
  --read-only --tmpfs /run \
  --cap-drop ALL --cap-add NET_BIND_SERVICE --cap-add SETUID --cap-add SETGID --cap-add CHOWN --cap-add KILL \
  --security-opt no-new-privileges:true \
  xerobi/time
```

Firewall: **UDP 123** (NTP) and **TCP 4460** (NTS key establishment) inbound.

### Check the server

```bash
docker exec time timed status      # sync state, upstreams, traffic, certificate expiry
```

All commands and everyday operations: [docs/usage.md](docs/usage.md).

### Check it from a client

```bash
# one-shot measurement (as root); prints the offset, then exits
chronyd -Q 'server time.example.com iburst nts'
```

For permanent use add `server time.example.com iburst nts` to `chrony.conf`, then confirm authentication with `chronyc -N authdata` (look for `Mode NTS` and a non-zero `Cook`).

<details><summary>Other clients</summary>

[ntpd-rs](https://github.com/pendulum-project/ntpd-rs):
```toml
[[source]]
mode = "nts"
address = "time.example.com"
```
`systemd-timesyncd` does not support NTS; use chrony or ntpd-rs.
</details>

## Configuration

Everything is an environment variable. Invalid values stop the container at start-up with a precise message, and every value that reaches `chrony.conf` is validated (no config injection).

| Variable | Default | Meaning |
|---|---|---|
| `TIME_HOSTNAME` | *required* | Public name clients use; must be in the certificate. |
| `TIME_CERT_FILE` / `TIME_KEY_FILE` | `/certs/fullchain.pem`, `/certs/privkey.pem` | Certificate chain and key. Watched and hot-reloaded. |
| `TIME_DEV` | `false` | Use a self-signed certificate when none is found. Never in production. |
| `TIME_UPSTREAM_NTS` | Cloudflare, Netnod, PTB x2 | Comma-separated **NTS** upstream servers. |
| `TIME_UPSTREAM_NTP` | *(empty)* | Optional plain NTP upstreams. Setting any relaxes "authenticated sources only". |
| `TIME_MIN_SOURCES` | `2` | Agreeing sources required before serving as synchronised. |
| `TIME_CLOCK_MODE` | `serve-only` | `serve-only`: never touches the host clock (no extra privileges). `discipline`: chronyd also steers the host clock (needs `--cap-add SYS_TIME`; for dedicated time hosts). |
| `TIME_ALLOW` | `all` | `all`, or comma-separated IPs/CIDRs allowed to query. |
| `TIME_RATE_LIMIT` | `interval 1 burst 16 leak 2` | chrony `ratelimit` options for NTP. |
| `TIME_NTS_RATE_LIMIT` | `interval 3 burst 16 leak 2` | chrony `ntsratelimit` options for NTS-KE. |
| `TIME_NTS_NTP_SERVER` | *(unset)* | Tell clients to use this host for NTP after NTS-KE (per-node names). |
| `TIME_NTP_PORT` / `TIME_NTS_PORT` | `123` / `4460` | Listening ports inside the container. |
| `TIME_IP_VERSION` | `auto` | `4`, `6` or `auto`. |
| `TIME_SCFILTER` | `true` | chronyd's seccomp filter (`-F 1`). |
| `TIME_METRICS_ADDR` | `127.0.0.1:9123` | Metrics/health listener; `off` to disable. |
| `TIME_EXTRA_CONF` | *(unset)* | Path to a file appended verbatim to `chrony.conf` (escape hatch). |
| `TIME_LOG_LEVEL` / `TIME_LOG_FORMAT` | `info` / `text` | `debug\|info\|warn\|error`, `text\|json`. |
| `TIME_CERT_CHECK_INTERVAL` | `1m` | How often the certificate files are re-checked. |
| `TIME_SYNC_BACKEND` | `none` | Cluster key sharing: `none`, `file` or `s3`. |
| `TIME_SYNC_ROLE` | `follower` | `leader` (exactly one node) or `follower`. |
| `TIME_SYNC_SECRET` | | Shared encryption secret, 24+ chars. `docker run --rm xerobi/time genkey`. |
| `TIME_SYNC_INTERVAL` | `1m` | Poll/publish interval. |
| `TIME_SYNC_BOOT_WAIT` | `30s` | How long a brand-new follower waits for keys before starting anyway. |
| `TIME_SYNC_PATH` | | File path for the `file` backend. |
| `TIME_S3_ENDPOINT` `_BUCKET` `_ACCESS_KEY` `_SECRET_KEY` | | S3-compatible store. `_REGION` defaults to `auto`, `_PREFIX` to `xerobi-time`. |

Secrets also accept a `_FILE` variant (`TIME_SYNC_SECRET_FILE`, `TIME_S3_SECRET_KEY_FILE`, ...) for Docker/Kubernetes secrets.

### Which clock mode?

`serve-only` (default) runs `chronyd -x`: it measures its own offset against the upstreams and answers clients with corrected time, but never adjusts the host clock. It needs no `SYS_TIME` and coexists with whatever already disciplines the host. On a **dedicated** time server, use `discipline` with `--cap-add SYS_TIME` and `--network host`, and make sure nothing else (timesyncd, another chronyd) is steering the same clock.

## Operations

**Health.** `docker ps` shows `healthy` only when chronyd is synchronised (stratum 1-15, reference found). `GET /healthz` on the metrics port returns the same verdict (503 with reasons otherwise).

**Metrics** (`/metrics`, Prometheus format; bind it privately):

| Metric | What to alert on |
|---|---|
| `xerobi_time_synchronised` | `== 0` for 10 min |
| `xerobi_time_sources_selected`, `_reachable` | below `TIME_MIN_SOURCES` |
| `xerobi_time_system_offset_seconds` | `abs() > 0.05` |
| `xerobi_time_tls_cert_expiry_timestamp_seconds` | `< time() + 14*86400` |
| `xerobi_time_keysync_last_success_timestamp_seconds` | older than 15 min (cluster) |
| `xerobi_time_ntp_packets_received_total`, `_dropped_total`, `xerobi_time_nts_ke_connections_*` | traffic, rate limiting |
| `xerobi_time_chronyd_restarts_total` | unexpected crashes |

**Certificates.** The supervisor re-checks the certificate files every minute. A *valid* new certificate (right hostname, matching key, not expired) is installed and chronyd restarts in well under a second (chrony only reads certificates at start-up). An *invalid* one is logged and ignored.

**Upgrades.** `docker pull` and recreate. NTS keys and clock drift live in the `/var/lib/chrony` volume, so clients' cookies stay valid across upgrades.

**Image tags.** `X.Y.Z`, `X.Y`, `X` and `latest` for releases; `edge` follows `main` and is rebuilt weekly for base-image security fixes. Pin production to a version or, better, a digest. Verify signatures:

```bash
cosign verify xerobi/time:latest \
  --certificate-identity-regexp 'https://github.com/xerobi/time/.*' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## Security model

- Only **NTS-authenticated upstreams** may steer the clock by default (`authselectmode require`).
- chronyd drops to an unprivileged user, runs under its seccomp filter, has **no** UDP/TCP command port (control is a unix socket inside the container), and the TLS key is root-owned (group-readable only), so the daemon cannot modify it.
- Key sharing: the NTS cookie keys are sealed with AES-256-GCM under a key derived from `TIME_SYNC_SECRET` (HKDF-SHA256). The bucket sees only ciphertext. Treat the secret like a TLS private key: anyone holding both the secret and bucket access can decrypt NTS cookies. Rotate it by changing it on all nodes.
- Rate limiting is on by default for both NTP and NTS-KE. NTP replies are the same size as requests (NTS cookies are replaced one for one), so the server is not an amplification vector.

Report vulnerabilities privately: see [SECURITY.md](SECURITY.md).

## Scope and roadmap

Deliberately simple today: a single static leader (promoting a follower is a one-variable change, see the [cluster guide](docs/cluster.md)), certificates from your ACME client of choice (the compose examples use lego), no built-in Anycast/BGP. Ideas welcome: built-in ACME, hardware timestamping (`hwtimestamp`), automatic leader election, Kubernetes manifests. Open an issue.

## Documentation

| | |
|---|---|
| [docs/setup.md](docs/setup.md) | Registries, GitHub secrets, first server, troubleshooting |
| [docs/usage.md](docs/usage.md) | The `timed` commands, checking a running server, chronyc, endpoints, using it from clients |
| [docs/certificates.md](docs/certificates.md) | Why NTS needs a certificate, how to get and renew one, checks and troubleshooting |
| [docs/cluster.md](docs/cluster.md) | Multi-region cluster with shared NTS keys |
| [docs/releasing.md](docs/releasing.md) | Release flow (GitHub Actions and manual script), verification, rollbacks |
| [docs/architecture.md](docs/architecture.md) | Design notes and verified chrony behaviour |
| [deploy/](deploy/README.md) | Compose examples: single node, production cluster, local 3-node cluster |

## Development

```bash
make test      # go vet + race tests; also validates the generated config with a real chronyd if installed
make smoke     # build the image and run it with hardened flags through real NTS-KE and NTP round trips
```

Design notes and the reasoning behind the sharp edges live in [docs/architecture.md](docs/architecture.md). Contributions: [CONTRIBUTING.md](CONTRIBUTING.md).

## License

[MIT](LICENSE). The image bundles [chrony](https://chrony-project.org) (GPL-2.0-or-later) from Debian; its source is available through Debian's package archive (`apt-get source chrony`).
