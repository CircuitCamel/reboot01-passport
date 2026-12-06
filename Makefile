# All Go caches live inside the repo so nothing is written outside it.
export GOPATH     := $(CURDIR)/.cache/go
export GOMODCACHE := $(CURDIR)/.cache/go/mod
export GOCACHE    := $(CURDIR)/.cache/go-build
export GOTOOLCHAIN := local

.PHONY: run build test tidy fmt

run:
	go run .

build:
	go build -o passport .

test:
	go test ./...

tidy:
	go mod tidy

fmt:
	gofmt -w .
