VERSION := $(shell tr -d ' \n' < VERSION)
COMMIT := $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)
BUILD_DATE := $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS := -X mework/internal/core.BuildVersion=$(VERSION) -X mework/internal/core.CommitSHA=$(COMMIT) -X mework/internal/core.BuildDate=$(BUILD_DATE)

.PHONY: dev-web build-web build test restart version

version:
	@echo "core=$(VERSION) commit=$(COMMIT) build_date=$(BUILD_DATE)"

dev-web:
	pnpm --dir web dev

build-web:
	pnpm --dir web typecheck && pnpm --dir web build

build: build-web
	go build -ldflags "$(LDFLAGS)" -o mework.new ./cmd/daemon && mv mework.new mework

test: build-web
	go test -race -count=1 ./...

restart: build
	systemctl --user restart mework.service
