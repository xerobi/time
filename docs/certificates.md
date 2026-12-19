# Certificates

## Why NTS needs a certificate

NTS has two steps. First the client opens a TLS connection to your server on **TCP 4460** (NTS-KE) to agree on keys and receive cookies. Then it asks for the time over **UDP 123**, authenticating every packet with those keys.

The TLS step is what proves the server is really `time.example.com`. So:

- the server needs a **TLS certificate for the hostname clients use** (`TIME_HOSTNAME`);
- clients must **trust the issuer** of that certificate. A certificate from a public CA such as Let's Encrypt works for everyone with no client setup.

UDP 123 itself uses no certificate. If NTS-KE fails, NTS clients refuse to use your server at all.

## What the certificate must look like

| Requirement | Detail |
|---|---|
| Name | `TIME_HOSTNAME` must appear in the certificate's *Subject Alternative Names* |
| Chain | the file must be the **full chain** (leaf first, then intermediates), e.g. `fullchain.pem` |
| Key | the private key must match the certificate (RSA or ECDSA both work) |
| Validity | not expired |
| Format | PEM files |

The container checks all of this at start-up and again on every renewal. A certificate that fails any check is **not installed**: at start-up the container stops with the reason, and later (during renewal) the running server keeps its current certificate and logs a warning.

## Choose how to get one

| Situation | Use |
|---|---|
| Public server, want it automatic | **A. lego sidecar** (compose example included) |
| Already run certbot or another ACME client | **B. Mount your existing files** |
| Internal/private network, own CA | **C. Private CA** (clients must trust it) |
| Just trying it out | **D. `TIME_DEV=true`** |
| Multi-region cluster | **E. See below** |

### A. Automatic Let's Encrypt with lego (recommended)

[`deploy/single-node/compose.yaml`](../deploy/single-node/compose.yaml) runs [lego](https://go-acme.github.io/lego/) next to the server. It requests the certificate using the **DNS-01 challenge** (it creates a temporary DNS record, so no inbound port 80/443 is needed) and renews it every 12 hours when less than 30 days remain.

```bash
cd deploy/single-node
cp .env.example .env     # fill in TIME_HOSTNAME, ACME_EMAIL, DNS_PROVIDER and your provider's API token
docker compose up -d
```

`DNS_PROVIDER` and its token variable come from lego's provider list: <https://go-acme.github.io/lego/dns/>. For Cloudflare use `DNS_PROVIDER=cloudflare` and `CLOUDFLARE_DNS_API_TOKEN` (a token with *Zone → DNS → Edit* for your zone).

The files appear in the `lego` volume as `certificates/<hostname>.crt` (already the full chain) and `.key`, which the compose file points `TIME_CERT_FILE` / `TIME_KEY_FILE` at.

### B. Mount certificates you already have

```bash
docker run ... \
  -e TIME_HOSTNAME=time.example.com \
  -e TIME_CERT_FILE=/etc/letsencrypt/live/time.example.com/fullchain.pem \
  -e TIME_KEY_FILE=/etc/letsencrypt/live/time.example.com/privkey.pem \
  -v /etc/letsencrypt:/etc/letsencrypt:ro \
  xerobi/time
```

Two rules that avoid most problems:

1. **Mount the directory, not single files.** Renewal tools replace files atomically; a bind-mounted single file keeps pointing at the old version. certbot's `live/` entries are also symlinks into `archive/`, so mount all of `/etc/letsencrypt`.
2. The container's root user must be able to read the files (normally true; certbot keys are root-owned).

Example certbot command for a DNS-validated certificate: `certbot certonly --dns-cloudflare --dns-cloudflare-credentials ~/.cloudflare.ini -d time.example.com --key-type ecdsa`. No renewal hook is needed: the container notices the new files itself.

### C. Private CA

Issue a certificate for `TIME_HOSTNAME` from your CA and mount it as in B. Every client must trust that CA. With chrony clients add the CA certificate to the client's `chrony.conf`:

```
server time.internal.example iburst nts
ntstrustedcerts /etc/chrony/my-ca.pem
```

### D. Trying it out

`-e TIME_DEV=true` (hostname defaults to `localhost`) generates a throwaway self-signed certificate in memory when no certificate files exist. Real clients reject it. Never use it for a public server; the container logs a warning when it is on.

### E. Multi-region cluster

Every node needs a valid certificate for the **same hostname**. Two approaches:

- **One certificate per node** (what [`deploy/cluster`](../deploy/cluster) does): each node runs lego and requests its own. Simple and independent, but Let's Encrypt allows only **5 identical certificates per week**, so bring a large cluster up over several days.
- **One shared certificate** you issue once elsewhere and distribute to all nodes (secrets manager, configuration management). Renewal then happens in one place; nodes pick up the new files automatically.

If you use `TIME_NTS_NTP_SERVER` (per-node names), each node's certificate must also include that node name.

## Renewal and reload

- The container re-reads the certificate files every `TIME_CERT_CHECK_INTERVAL` (default **1 minute**).
- When the files change and the new certificate is valid, it is installed and chronyd restarts. This takes well under a second, because chrony only reads certificates at start-up. NTS keys and clients' cookies survive.
- A new certificate that is invalid (wrong host, expired, key mismatch) is ignored and logged: `ignoring unusable TLS certificate; keeping the installed one`.
- Warnings appear in the log when 14 days or less remain: `TLS certificate expires soon; check your renewal job`.

**Monitor it.** Alert on the metric `xerobi_time_tls_cert_expiry_timestamp_seconds < time() + 14*86400`. If the certificate expires, NTS clients can no longer connect (and the container reports unhealthy).

## Check that it works

From any machine:

```bash
# is NTS-KE answering with the right certificate? (look for ALPN ntske/1 and Verify return code: 0 (ok))
echo | openssl s_client -connect time.example.com:4460 -alpn ntske/1 -tls1_3 2>/dev/null \
  | grep -E 'ALPN protocol|Verify return code|subject=|notAfter'

# when does it expire?
echo | openssl s_client -connect time.example.com:4460 -alpn ntske/1 -tls1_3 2>/dev/null \
  | openssl x509 -noout -enddate

# a real NTS client (as root): shows the measured offset if authentication succeeded
chronyd -Q 'server time.example.com iburst nts'
```

Check your files before deploying them:

```bash
openssl x509 -in fullchain.pem -noout -subject -enddate -ext subjectAltName   # names and expiry
openssl verify -untrusted fullchain.pem fullchain.pem                         # chain is complete
# certificate and key belong together (both lines must print the same hash)
openssl x509 -in fullchain.pem -noout -pubkey | sha256sum
openssl pkey -in privkey.pem -pubout | sha256sum
```

## Troubleshooting

| Message or symptom | Cause and fix |
|---|---|
| `TLS certificate: cannot read certificate ...` | the paths in `TIME_CERT_FILE` / `TIME_KEY_FILE` do not exist inside the container; check the volume mount |
| `certificate is not valid for TIME_HOSTNAME=...` | the name is missing from the certificate's SANs; reissue it for exactly this name |
| `certificate and key do not form a valid pair` | wrong key file, or the files come from different issuances |
| `certificate expired on ...` | renewal is not working; check the lego/certbot logs and DNS credentials |
| Container works but renewed certificate is never picked up | single-file bind mount (mount the directory), or the renewal tool writes elsewhere |
| Clients: `certificate not trusted` / `unable to get local issuer certificate` | `TIME_DEV` certificate, private CA not trusted by the client, or `cert.pem` without intermediates (use the full chain) |
| Clients: `certificate is not yet valid` / `expired` while yours is fine | the **client's** clock is badly wrong. Certificate checks need roughly correct time. A client that is hours or days off can fix the clock once with a plain NTP source, then switch to NTS (chrony also has `nocerttimecheck` for first-start use) |
| lego: `rate limit` | Let's Encrypt limits (5 identical certificates per week, 50 per domain per week). Wait, or use the shared-certificate approach above |
| lego: `DNS-01 ... could not` / `propagation` | wrong API token or zone; run lego manually with `--dns.propagation-wait` and check provider docs |
