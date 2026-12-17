MIGRATIONS_DIR := internal/repository/migrations

.PHONY: all build install test fmt fmt-check vet lint check migration

all: check build

## build: build ./ndo
build:
	go build .

## install: install ndo into $(go env GOBIN) or ~/go/bin
install:
	go install .

## test: run every test with the race detector
test:
	go test -race ./...

## fmt: format the code
fmt:
	gofmt -s -w .

## fmt-check: fail if any file needs gofmt -s
fmt-check:
	@out="$$(gofmt -s -l .)"; if [ -n "$$out" ]; then echo "needs gofmt -s:"; echo "$$out"; exit 1; fi

## vet: run go vet
vet:
	go vet ./...

## lint: run golangci-lint (v2)
lint:
	golangci-lint run

## check: everything that must pass before a change is done
check: fmt-check vet lint test

## migration name=<description>: create a new migration pair
migration:
	@test -n "$(name)" || { echo "usage: make migration name=<description>"; exit 1; }
	migrate create -ext sql -dir $(MIGRATIONS_DIR) $(name)
