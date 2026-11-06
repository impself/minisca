.PHONY: build run test test-race vet fmt fmt-check doccheck check clean

build:
	go build -o main.exe ./cmd/minisca

run:
	go run ./cmd/minisca

test:
	go test ./...

test-race:
	go test -race ./...

vet:
	go vet ./...

fmt:
	gofmt -w ./cmd ./internal

fmt-check:
	@files="$$(gofmt -l ./cmd ./internal)"; \
	if [ -n "$$files" ]; then echo "gofmt 未通过:"; echo "$$files"; exit 1; fi

doccheck:
	python scripts/doccheck/verify_project_doc.py
	python scripts/doccheck/verify_mvp_doc.py

check: fmt-check vet test doccheck

clean:
	rm -f main.exe
