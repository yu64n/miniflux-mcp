.PHONY: help fmt lint test build check

help:
	@echo "make help   Show targets"
	@echo "make fmt    Format Go files"
	@echo "make lint   Run golangci-lint"
	@echo "make test   Run tests with race detection"
	@echo "make build  Build the server"
	@echo "make check  Run lint, test and build"

fmt:
	go fmt ./...

lint:
	golangci-lint run ./...

test:
	go test -race ./...

build:
	go build ./...
	go build -o miniflux-mcp ./cmd/miniflux-mcp

check: lint test build
