.PHONY: migrate build build-web run test test-race vet fmt fmt-check agent-check eval-check web-check semgrep-check doccheck check clean

build:
	go build -o main.exe ./cmd/minisca

build-web:
	cd web && npm run build && npm run check-bundle

run:
	go run ./cmd/minisca serve

test:
	go test ./cmd/... ./internal/...

test-race:
	go test -race -p 1 ./cmd/... ./internal/...

vet:
	go vet ./cmd/... ./internal/...

migrate:
	go run ./cmd/minisca db migrate

fmt:
	gofmt -w ./cmd ./internal

fmt-check:
	$(if $(strip $(shell gofmt -l ./cmd ./internal)),$(error Go files require gofmt),$(info gofmt OK))

agent-check:
	cd agent && uv run --locked python -m compileall -q src tests
	cd agent && uv run --locked python -B -m unittest discover -s tests

eval-check:
	cd eval && uv run --locked python -m compileall -q src tests
	cd eval && uv run --locked python -B -m unittest discover -s tests

web-check:
	cd web && npm run typecheck && npm test

semgrep-check:
	PYTHONUTF8=1 semgrep scan --metrics=off --test rules/semgrep

doccheck: AGENTS.md README.md prd.md arch.md DESIGN.md HANDOFF.md docs/PROGRESS.md
	$(if $(filter 1,$(words $(wildcard docs/outputs/CodeScan-Distributed-*.md))),$(info docs OK),$(error Expected one development plan in docs/outputs))

check: fmt-check vet agent-check eval-check web-check build-web semgrep-check test-race doccheck

clean:
	rm -f main.exe
