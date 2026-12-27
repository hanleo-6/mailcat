VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
PREFIX  ?= $(HOME)/.local/bin

.PHONY: build install test lint fmt check clean

build:
	go build -trimpath -ldflags="$(LDFLAGS)" -o mailcat ./cmd/mailcat

install:
	mkdir -p "$(PREFIX)"
	go build -trimpath -ldflags="$(LDFLAGS)" -o "$(PREFIX)/mailcat" ./cmd/mailcat

test:
	go test -race ./...

lint:
	golangci-lint run

fmt:
	golangci-lint fmt

check: fmt lint test

clean:
	rm -f mailcat
