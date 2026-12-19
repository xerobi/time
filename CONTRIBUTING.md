# Contributing

Issues and pull requests are welcome.

```bash
make test     # go vet + go test -race (installs nothing; uses chronyd if present)
make smoke    # builds the image and runs the hardened end-to-end smoke test (needs Docker, openssl, python3)
```

Guidelines
- Keep the Go code dependency-free unless there is a strong reason.
- Every setting is a `TIME_*` variable, validated in `internal/config`, documented in the README table.
- Anything that ends up in `chrony.conf` must be validated before rendering.
- Add a test with each behaviour change; keep `gofmt` clean.
- Conventional, descriptive commit messages. By contributing you agree your work is licensed under the MIT license.

Releases: see [docs/releasing.md](docs/releasing.md).
