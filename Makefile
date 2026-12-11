SHELL := /bin/sh
PATH := $(shell go env GOPATH)/bin:$(PATH)
export PATH

.PHONY: all gen gen-proto gen-openapi gen-ts build-web fmt vet lint test build upgrade check-drift ci

all: build

gen: gen-proto gen-openapi gen-ts

gen-proto:
	@mkdir -p api/gen/nodepb
	protoc --proto_path=api/proto \
		--go_out=api/gen/nodepb --go_opt=paths=source_relative \
		api/proto/node.proto

gen-openapi:
	@mkdir -p api/gen/openapi
	oapi-codegen -config api/oapi-codegen.yaml api/openapi.yaml

gen-ts:
	pnpm --dir web run gen:api

build-web:
	pnpm --dir web run build

fmt:
	gofmt -s -w .

vet:
	go vet ./...

lint:
	golangci-lint run ./...

test:
	go test -race -count=1 ./...

build: build-web
	@mkdir -p bin
	go build -o bin/alex ./cmd/alex

upgrade:
	go run ./cmd/alex upgrade $(UPGRADE_ARGS)

check-drift: gen
	git diff --exit-code -- api/gen web/src/api/schema.gen.ts

ci: vet lint test check-drift
	pnpm --dir web run typecheck
	python3 scripts/affectui-pull.py --verify-headers
	@test -z "$$(gofmt -s -l .)" || (echo "Unformatted files:" && gofmt -s -l . && exit 1)
