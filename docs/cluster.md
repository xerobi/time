# Running a multi-region cluster

Goal: one hostname (`time.example.com`), several servers in different regions, and clients that can fetch NTS cookies from any node and use them on any other.

```
                      time.example.com  (latency/geo DNS with health checks)
              ┌───────────────┼────────────────┐
        ┌─────▼────┐    ┌─────▼────┐     ┌─────▼────┐
        │ Frankfurt│    │ Singapore│     │ Virginia │
        │ LEADER   │    │ follower │     │ follower │
        └─────┬────┘    └─────▲────┘     └─────▲────┘
              │  publishes    │  poll          │ poll
              └──────►  S3-compatible bucket  ◄┘
                      (AES-256-GCM sealed NTS keys)
```

## Why keys must be shared

During NTS-KE the server hands the client *cookies*: opaque blobs encrypted with the server's secret cookie keys. The client then sends one cookie with every NTP request. A node can only accept cookies encrypted with keys it holds. With independent nodes behind one DNS name, a client that did NTS-KE with Frankfurt and later resolves to Singapore would be rejected. Sharing the keys makes every node interchangeable.

## How sharing works

- One node is the **leader**. Its chronyd generates and rotates the keys (weekly, chrony's default). Every new key file is sealed (AES-256-GCM, key derived from `TIME_SYNC_SECRET`) and uploaded.
- **Followers** never rotate (`ntsrotate` is set to a year). They poll the bucket every `TIME_SYNC_INTERVAL`; when the keys change they stop chronyd, swap the key file, and start it again (well under a second). chronyd keeps previous keys, so cookies issued shortly before a rotation stay valid.
- A node that joins reads the shared keys **before** chronyd starts, so it serves cookies issued elsewhere from its first packet.

## Setup

1. **Bucket.** Create a private bucket (e.g. Cloudflare R2 `xerobi-time`) and an access key limited to that bucket with object read/write. No public access, no lifecycle rules needed.
2. **Secret.** `docker run --rm xerobi/time genkey` and keep it in your secret manager. Same value on every node.
3. **Leader first.** On one node use [deploy/cluster](../deploy/cluster) with `TIME_SYNC_ROLE=leader`. Wait for the log line `published NTS keys`.
4. **Followers.** Same compose file and `.env`, `TIME_SYNC_ROLE=follower` (the default). They log `adopted shared NTS keys` at start.
5. **DNS.** Create `time.example.com` with latency-based or geo routing (Cloudflare Load Balancing, Route 53, NS1, ...), TTL 60-300 s. Use a **TCP health check on port 4460**: it exercises the TLS stack and certificate, and removes a node whose certificate expired. Keep the metrics port private.
6. **Verify.** From a client: `chronyc -N authdata` shows `Mode NTS` and cookies. Compare nodes with `curl -s <node-private>:9123/metrics | grep keysync` (`keysync_last_success` should be recent everywhere).

Certificates: every node obtains its own certificate for the same name with DNS-01 (the compose file does this with lego). Let's Encrypt allows 5 identical certificates per week, so bring nodes up over a few days if you have many.

## Failure modes

| Situation | What happens |
|---|---|
| Leader down | Followers keep serving with the keys they hold. No rotation happens meanwhile, so cookies keep working. Promote a follower if the outage is long: set `TIME_SYNC_ROLE=leader` on it and recreate it. It keeps its current keys and resumes rotation. Make sure the old leader stays down (two leaders would overwrite each other). |
| Bucket unreachable | Nodes keep serving. `keysync_errors_total` rises. After the leader's next weekly rotation there is a window of up to about two sync intervals where cookies issued by the leader are unknown to followers; chrony clients recover by repeating NTS-KE. |
| New node, bucket down | Waits up to `TIME_SYNC_BOOT_WAIT`, then starts with its own keys and converges on the next successful poll. |
| Wrong `TIME_SYNC_SECRET` | Fatal at start (`cannot decrypt shared NTS keys`), so a typo can never silently split the cluster. |
| Rotate the secret | Set the new value on all nodes and recreate them (leader last). Keys are re-published under the new secret. Do this if the secret may have leaked. |
| Add a region | Deploy a follower, wait for `adopted shared NTS keys` and a healthy `/healthz`, then add it to DNS. |

## Per-node names (optional)

If you want clients to talk NTP to a specific node after NTS-KE (for example `fra.time.example.com`), set `TIME_NTS_NTP_SERVER` on that node and include the name in its certificate.

## Sizing and placement

A small VM handles a large number of NTP clients. Prefer providers with good, stable clocks and low jitter, and avoid noisy shared hosts. For the best accuracy run `TIME_CLOCK_MODE=discipline` on dedicated hosts and keep `TIME_MIN_SOURCES` at 2 or more, with upstreams in different networks.
