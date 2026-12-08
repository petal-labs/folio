.PHONY: build test test-race vet fmt lint clean install

BINARY := folio
BUILD_TAGS := sqlite_fts5
VERSION ?= dev
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo "none")
DATE ?= $(shell date -u +"%Y-%m-%dT%H:%M:%SZ")
LDFLAGS := -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.buildDate=$(DATE)

build:
	CGO_ENABLED=1 go build -tags $(BUILD_TAGS) -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/folio

install:
	CGO_ENABLED=1 go install -tags $(BUILD_TAGS) -ldflags "$(LDFLAGS)" ./cmd/folio

test:
	CGO_ENABLED=1 go test -tags $(BUILD_TAGS) ./...

test-race:
	CGO_ENABLED=1 go test -race -tags $(BUILD_TAGS) ./...

vet:
	CGO_ENABLED=1 go vet -tags $(BUILD_TAGS) ./...

lint:
	CGO_ENABLED=1 golangci-lint run --build-tags=$(BUILD_TAGS) ./...

fmt:
	gofmt -s -w .

clean:
	rm -f $(BINARY)
