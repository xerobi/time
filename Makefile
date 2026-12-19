IMAGE   ?= xerobi/time:dev
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
LDFLAGS  = -s -w -X github.com/xerobi/time/internal/version.Version=$(VERSION) -X github.com/xerobi/time/internal/version.Commit=$(COMMIT)

.PHONY: build test lint docker smoke fmt publish-dry publish version release
build:        ## build the supervisor binary into ./bin
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/timed ./cmd/timed
test:         ## unit tests (the chronyd config test runs if chronyd is installed)
	go vet ./... && go test -race -cover ./...
fmt:
	gofmt -w .
lint:         ## needs golangci-lint v2
	@command -v golangci-lint >/dev/null || { echo "golangci-lint not found. Install: go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest"; exit 1; }
	golangci-lint run
docker:       ## build the image for the local architecture
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) -t $(IMAGE) .
smoke: docker ## build, then run the hardened end-to-end smoke test
	scripts/smoke.sh $(IMAGE)
publish-dry:  ## dry-run a release: make publish-dry V=1.2.3
	@test -n "$(V)" || { echo "usage: make publish-dry V=1.2.3"; exit 2; }
	scripts/publish.sh --version $(V)
publish:      ## really publish to Docker Hub + GHCR: make publish V=1.2.3
	@test -n "$(V)" || { echo "usage: make publish V=1.2.3"; exit 2; }
	scripts/publish.sh --version $(V) --push
version:      ## show the latest release and the next patch/minor/major
	@scripts/version.sh
release:      ## cut a release: make release BUMP=patch|minor|major  (dry run; add PUSH=1 to do it)
	@test -n "$(BUMP)" || { echo "usage: make release BUMP=patch|minor|major [PUSH=1]"; exit 2; }
	scripts/release.sh $(BUMP) $(if $(PUSH),--push)
