LDFLAGS ?= -ldflags "-s -w"

all: build

build:
	CGO_ENABLED=0 go build -trimpath $(LDFLAGS) -o lua ./cmd/lua

fmt:
	@go fmt ./...

test:
	@go test -count=1 ./...

test-short:
	@go test -short -count=1 ./...

test-race:
	@go test -race -short -count=1 ./...

test-race-full:
	@go test -race -count=1 ./...

test-nonumloop:
	@go test -tags nonumloop -count=1 .

test-checkptr:
	@go test -gcflags=all=-d=checkptr -short -count=1 ./...

diff:
	@go test -count=1 -run TestDiff ./cmd/lua

check:
	@./tools/check.sh

lint:
	@golangci-lint run

soak:
	@go run ./tools/soak -dur 30s -workers 4

clean:
	@rm -f lua

.PHONY: all build fmt test test-short test-race test-race-full test-nonumloop test-checkptr diff check lint soak clean
