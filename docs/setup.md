# Setup guide

Everything you need to prepare once: registries, repository, secrets, and your first server. After this, releasing is just pushing a tag ([releasing.md](releasing.md)).

## 1. Docker Hub

1. Create the organisation/user **`xerobi`** and a **public repository `time`** (so the image is `xerobi/time`).
2. *Account settings → Security → New access token*: name it `github-actions-xerobi-time`, scope **Read, Write, Delete** (this scope is required for the README/description sync; a Read & Write token cannot update the Docker Hub page). Copy the token once.

## 2. GitHub

1. Create the repository **`xerobi/time`** (public) and push this project to it.
2. *Settings → Secrets and variables → Actions → New repository secret*:

   | Secret | Value |
   |---|---|
   | `DOCKERHUB_USERNAME` | Docker Hub user that owns the token |
   | `DOCKERHUB_TOKEN` | the access token from step 1 |

   `GITHUB_TOKEN` (for ghcr.io and releases) is provided automatically.
3. *Settings → Actions → General → Workflow permissions*: **Read and write permissions**.
4. *Settings → Branches*: protect `main` (require the `CI` checks: `go`, `lint`, `docker`).
5. *Settings → Security*: enable private vulnerability reporting (referenced by `SECURITY.md`) and Dependabot alerts.
6. After the **first** publish, open the package on GitHub (*Packages → time → Package settings*): link it to the repository and set visibility to **Public**. GHCR packages start private.

## 3. Local tools (only for manual releases)

| Tool | Why |
|---|---|
| Docker with buildx | multi-arch build |
| `git`, `go` | tests, version info |
| `cosign` ([install](https://docs.sigstore.dev/cosign/installation/)) | optional keyless signing |
| `gh` (GitHub CLI) | optional: supplies your GHCR login automatically |
| `curl`, `python3` | used to sync the README to Docker Hub |

Credentials for `scripts/publish.sh --push`:

```bash
export DOCKERHUB_USERNAME=you   DOCKERHUB_TOKEN=...          # Docker Hub access token
export GHCR_USER=you            GHCR_TOKEN=ghp_...           # PAT with write:packages (or just: gh auth login)
```

## 4. First server

1. **DNS:** create an `A` (and `AAAA`) record for your hostname, e.g. `time.xerobi.com`, pointing at the server.
2. **Firewall:** allow inbound **UDP 123** and **TCP 4460**. Nothing else needs to be public.
3. **Free the port:** UDP 123 must be free. If `systemd-timesyncd` or another NTP daemon listens on it, it is bound to the host clock; either disable it (`sudo systemctl disable --now systemd-timesyncd`) or keep it and run this image on another host.
4. **Start:**
   - certificates explained in [certificates.md](certificates.md);
   - certificate management included: [`deploy/single-node/compose.yaml`](../deploy/single-node/compose.yaml) (fill in `.env` with your DNS provider token),
   - or bring your own certificate: [`deploy/single-node/compose.simple.yaml`](../deploy/single-node/compose.simple.yaml).
5. **Verify from another machine:**
   ```bash
   chronyd -Q 'server time.xerobi.com iburst nts'      # prints the offset and exits (needs root)
   echo | openssl s_client -connect time.xerobi.com:4460 -alpn ntske/1 -tls1_3 2>/dev/null | grep -E 'ALPN|Verify return'
   ```
   On the server: `docker ps` should show `healthy` within a minute or two.

## 5. Going multi-region

Follow [cluster.md](cluster.md) (bucket, secret, leader, followers, DNS). To rehearse it first, run [`deploy/cluster-local`](../deploy/cluster-local) on your laptop.

## Troubleshooting

| Symptom | Likely cause |
|---|---|
| Container exits: `TIME_HOSTNAME is required` | set `TIME_HOSTNAME`, or `TIME_DEV=true` to try it out |
| `certificate is not valid for TIME_HOSTNAME` | the certificate's names do not include the hostname |
| `Could not open NTP socket` / address in use | another NTP daemon holds UDP 123 (see step 4.3) |
| `unhealthy: not synchronised` for minutes | upstream NTS servers unreachable (outbound TCP 4460 and UDP 123 must be allowed) |
| `cannot signal chronyd` in logs | `KILL` capability was dropped; add `cap_add: KILL` |
| `cannot decrypt shared NTS keys` | `TIME_SYNC_SECRET` differs between nodes |
| Clients: `NTS-KE ... certificate not trusted` | self-signed/`TIME_DEV` cert, wrong name, or incomplete chain (use `fullchain.pem`) |

## README not showing on Docker Hub?

Docker Hub's page text is **not** part of the image; it is set through its API, separately from `docker push`.

| Check | Fix |
|---|---|
| Release workflow log, step *Sync Docker Hub description*: **skipped** | it runs only for `v*` tags and `main`; re-run on one of those |
| Step failed with 401/403 | the token needs **Read, Write, Delete** scope and the user must be an owner/admin of the `xerobi` organisation |
| Pushed with `scripts/publish.sh` | it runs `scripts/sync-dockerhub.sh` after the push (set `DOCKERHUB_USERNAME`/`DOCKERHUB_TOKEN`; `--no-readme` skips it). If it fails, the push still happened; read the error and re-run just the sync (see below) |
| Page empty on GHCR | GHCR shows the README of the linked repository: link the package to `xerobi/time` (*Package settings → Connect repository*) |
| Text cut off | Docker Hub limits the full description to 25,000 bytes |

**Fix or test the Docker Hub page on its own** (no rebuild, no push):

```bash
export DOCKERHUB_USERNAME=you DOCKERHUB_TOKEN=...
scripts/sync-dockerhub.sh
```

It sets both the short description and the README, prints what Docker Hub answered at each step, and reads the page back to confirm it. Typical results: `403` means the token lacks *Read, Write, Delete* scope or the user is not an owner/admin of the `xerobi` organisation; `404` means the repository `xerobi/time` does not exist yet (create it on Docker Hub first).
