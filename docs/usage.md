# Using xerobi/time

Two audiences: **operators** running the server (this page) and **clients** that use it (last section).

## What `timed` is

`timed` is the program that runs inside the container. It configures and supervises chrony, so you normally never start it yourself: it is the image's entrypoint. The other subcommands are for inspecting a running server with `docker exec`.

| Command | What it does | Exit code |
|---|---|---|
| `timed` or `timed run` | Runs the server (the container default) | `0` clean shutdown, `1` fatal error, `2` invalid configuration |
| `timed status` | Human-readable state of a running server | `0` synchronised, `1` not synchronised or unreachable |
| `timed healthcheck` | Silent check used by Docker's `HEALTHCHECK` | `0` healthy, `1` unhealthy |
| `timed genkey` | Prints a random 64-hex-character secret for `TIME_SYNC_SECRET` | `0` |
| `timed version` | Prints the `timed` and chrony versions | `0` |
| `timed help` | Prints the command list | `0` |

Everything else is configured with `TIME_*` environment variables ([README](../README.md#configuration)). There are no flags.

## Everyday commands

Assume the container is called `time` (`docker run --name time ...` or the compose service name; with compose use `docker compose exec time ...`).

```bash
# Is it working? One-screen summary
docker exec time timed status
```

```
xerobi/time 1.4.2 (48ec2488845a)
hostname      time.example.com
clock mode    serve-only
key sync      s3 (follower)

state         synchronised
stratum       2
offset        +0.000012 s (system clock vs NTP time)
upstreams     4 configured, 4 reachable, 3 in use
served        NTP 120394 requests (211 dropped), NTS-KE 5120 sessions (0 dropped), 98211 authenticated
certificate   valid until 2027-02-01 (43 days)
```

`served` counts since chronyd last started (it restarts after a certificate renewal or a key rotation, so counters reset). `dropped` includes rate-limited requests, which is normal on a public server.

```bash
docker logs -f time                      # live logs (see TIME_LOG_LEVEL / TIME_LOG_FORMAT)
docker ps --format '{{.Names}}: {{.Status}}'   # shows (healthy) once synchronised
docker run --rm xerobi/time genkey       # new TIME_SYNC_SECRET for a cluster
docker run --rm xerobi/time version      # versions, no server needed
```

## Looking deeper with chronyc

The image contains chrony's own tool. The control socket lives at a fixed path, so add `-h`:

```bash
alias tchronyc='docker exec time chronyc -h /run/xerobi-time/chrony/chronyd.sock'

tchronyc tracking        # detailed offset, frequency error, root delay/dispersion
tchronyc sources -v      # each upstream: reachability, offset, jitter ('*' = in use)
tchronyc serverstats     # request and NTS-KE counters
tchronyc clients         # who is querying you (most active clients)
tchronyc authdata        # NTS state of the upstream sources
```

Read-only commands are safe. Do not use `chronyc` to change settings; change the `TIME_*` variables and recreate the container instead, since the configuration file is regenerated at every start.

## Health and metrics endpoints

Enabled by default on `127.0.0.1:9123` **inside** the container (`TIME_METRICS_ADDR`). To scrape from outside, set `TIME_METRICS_ADDR=0.0.0.0:9123` and publish the port to a private interface only, e.g. `-p 127.0.0.1:9123:9123`.

| Path | Returns |
|---|---|
| `/healthz`, `/readyz` | `200 ok`, or `503` with the reasons (not synchronised, chronyd down, certificate expired) |
| `/metrics` | Prometheus metrics (`xerobi_time_*`, list in the README) |

```bash
curl -s http://127.0.0.1:9123/healthz
curl -s http://127.0.0.1:9123/metrics | grep xerobi_time_synchronised
```

## Where things are inside the container

| Path | Content |
|---|---|
| `/usr/local/bin/timed` | the supervisor |
| `/run/xerobi-time/chrony.conf` | the generated chrony configuration (read it to see exactly what is running) |
| `/run/xerobi-time/chrony/chronyd.sock` | chronyd control socket |
| `/run/xerobi-time/tls/` | the installed certificate and key (root-owned) |
| `/var/lib/chrony/` | **volume:** NTS cookie keys (`ntskeys`), clock drift file |

```bash
docker exec time cat /run/xerobi-time/chrony.conf
```

## Using the server as a client

Once it is running (say at `time.example.com`):

**chrony** - add to `/etc/chrony/chrony.conf`, then restart chrony:

```
server time.example.com iburst nts
```

Verify: `chronyc sources -v` shows the server, and `chronyc -N authdata` shows `Mode NTS` with a non-zero cookie count.

**One-off check** (needs root, changes nothing): `chronyd -Q 'server time.example.com iburst nts'`

**ntpd-rs**:

```toml
[[source]]
mode = "nts"
address = "time.example.com"
```

**Plain NTP clients** (no authentication, for devices without NTS support) can use the same host on UDP 123: `ntpdate -q time.example.com`, or `sntp time.example.com`.

`systemd-timesyncd` has no NTS support; install chrony instead. Windows and most routers do not support NTS yet and can only use plain NTP.

## Common situations

| I want to... | Do this |
|---|---|
| see if a new deployment works | `docker exec time timed status`, then from another machine `chronyd -Q 'server HOST iburst nts'` |
| know why it is unhealthy | `docker exec time timed status` and `docker logs --tail 50 time` |
| see who is using my server | `docker exec time chronyc -h /run/xerobi-time/chrony/chronyd.sock clients` |
| change a setting | edit the `TIME_*` variable, then `docker compose up -d` (or recreate the container) |
| confirm cluster keys match | `docker exec NODE sha256sum /var/lib/chrony/ntskeys` on each node (hashes must be equal) |
| check my certificate expiry | `timed status` line `certificate`, or the metric `xerobi_time_tls_cert_expiry_timestamp_seconds` |
