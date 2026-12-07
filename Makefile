# All Go caches live inside the repo so nothing is written outside it.
export GOPATH     := $(CURDIR)/.cache/go
export GOMODCACHE := $(CURDIR)/.cache/go/mod
export GOCACHE    := $(CURDIR)/.cache/go-build
export GOTOOLCHAIN := local

.PHONY: run build test tidy fmt full

run:
	go run ./cmd/passport

build:
	go build -o passport ./cmd/passport

test:
	go test ./...

tidy:
	go mod tidy

fmt:
	gofmt -w cmd internal web

# Pull the latest code (rebasing any local commits), rebuild, and run.
# Stops before building if the pull fails (e.g. uncommitted changes or a conflict).
full:
	git pull --rebase
	$(MAKE) build
	exec ./passport
