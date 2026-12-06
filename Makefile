# All Go caches live inside the repo so nothing is written outside it.
export GOPATH     := $(CURDIR)/.cache/go
export GOMODCACHE := $(CURDIR)/.cache/go/mod
export GOCACHE    := $(CURDIR)/.cache/go-build
export GOTOOLCHAIN := local

.PHONY: run build test tidy fmt update

run:
	go run .

build:
	go build -o passport .

test:
	go test ./...

tidy:
	go mod tidy

fmt:
	gofmt -w *.go

# Pull the latest code (rebasing any local commits), rebuild, and run.
# Stops before building if the pull fails (e.g. uncommitted changes or a conflict).
update:
	git pull --rebase
	$(MAKE) build
	exec ./passport
