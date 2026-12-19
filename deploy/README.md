# Deployment examples

| Folder / file | Use it for |
|---|---|
| [`single-node/compose.simple.yaml`](single-node/compose.simple.yaml) | One server, you bring the certificate (certbot, own CA). Start here. |
| [`single-node/compose.yaml`](single-node/compose.yaml) | One server with **automatic Let's Encrypt certificates** (lego sidecar, DNS-01). |
| [`cluster/`](cluster) | **Production multi-region cluster** node: lego certificates + shared NTS keys through an S3-compatible bucket. One folder per node, same file everywhere. |
| [`cluster-local/`](cluster-local) | Three nodes plus MinIO on **one machine** to see key sharing work (`./check.sh`). For experimenting only. |

Every example runs read-only, with all capabilities dropped except `NET_BIND_SERVICE`, `SETUID`, `SETGID`, `CHOWN` and `KILL`. Add `SYS_TIME` only if you set `TIME_CLOCK_MODE=discipline`.
