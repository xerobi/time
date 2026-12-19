# Changelog

## Unreleased

## 0.1.1 - 2026-12-19
- Initial implementation: chrony NTP + NTS server image, Go supervisor, certificate hot-reload, multi-node NTS key sharing (file / S3-compatible), Prometheus metrics, multi-arch signed releases.
- Automatic versioning: `make version`, `make release BUMP=patch|minor|major`, `scripts/publish.sh --bump`, and a one-click *Release* workflow.
- `scripts/publish.sh` for manual publishing to Docker Hub and GHCR; setup and releasing guides; simple, cluster and local-cluster compose examples.
