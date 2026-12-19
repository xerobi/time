IMAGE   ?= xerobi/time:dev
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
LDFLAGS  = -s -w -X github.com/xerobi/time/internal/version.Version=$(VERSION) -X github.com/xerobi/time/internal/version.Commit=$(COMMIT)

.PHONY: build test lint docker smoke fmt publish-dry publish
build:        ## build the supervisor binary into ./bin
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/timed ./cmd/timed
test:         ## unit tests (the chronyd config test runs if chronyd is installed)
	go vet ./... && go test -race -cover ./...
fmt:
	gofmt -w .
lint:
	golangci-lint run
docker:       ## build the image for the local architecture
	docker build --build-arg VERSION=$(VERSION) --build-arg COMMIT=$(COMMIT) -t $(IMAGE) .
smoke: docker ## build, then run the hardened end-to-end smoke test
	scripts/smoke.sh $(IMAGE)
publish-dry:  ## dry-run a release: make publish-dry V=1.2.3
	scripts/publish.sh --version $(V)
publish:      ## really publish to Docker Hub + GHCR: make publish V=1.2.3
	scripts/publish.sh --version $(V) --push
