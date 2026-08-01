.PHONY: build test integration generate up down status bench

build:
	go build ./cmd/server ./cmd/bench ./cmd/concurrency-check ./cmd/grpc-client

test:
	go test -race ./...

integration:
	./scripts/integration.sh

generate:
	docker run --rm --user "$$(id -u):$$(id -g)" -e BUF_CACHE_DIR=/tmp/buf-cache \
		-v "$$(pwd):/workspace" -w /workspace bufbuild/buf:1.57.2 generate

up:
	./scripts/dev.sh up

down:
	./scripts/dev.sh down

status:
	./scripts/dev.sh status

bench:
	go run ./cmd/bench -out evidence/latest.json
