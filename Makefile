.PHONY: build run test test-race vet fmt fmt-check doccheck check clean

build:
	go build -o main.exe ./cmd/minisca

run:
	go run ./cmd/minisca

test:
	go test ./cmd/... ./internal/...

test-race:
	go test -race ./cmd/... ./internal/...

vet:
	go vet ./cmd/... ./internal/...

fmt:
	gofmt -w ./cmd ./internal

fmt-check:
	$(if $(strip $(shell gofmt -l ./cmd ./internal)),$(error Go files require gofmt),$(info gofmt OK))

doccheck: AGENTS.md README.md
	$(if $(wildcard docs/outputs/CodeScan-Distributed-*.md),$(info docs OK),$(error Development plan missing))

check: fmt-check vet test doccheck

clean:
	rm -f main.exe
