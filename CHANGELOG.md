# Changelog

## Unreleased
- Initial implementation: chrony NTP + NTS server image, Go supervisor, certificate hot-reload, multi-node NTS key sharing (file / S3-compatible), Prometheus metrics, multi-arch signed releases.
- `timed status`: one-screen summary of a running server; new usage guide (`docs/usage.md`).
- Automatic versioning: `make version`, `make release BUMP=patch|minor|major`, `scripts/publish.sh --bump`, and a one-click *Release* workflow.
- `scripts/sync-dockerhub.sh`: sets the Docker Hub short description and README and verifies them; called by `publish.sh`.
- `scripts/publish.sh` for manual publishing to Docker Hub and GHCR; setup and releasing guides; simple, cluster and local-cluster compose examples.
