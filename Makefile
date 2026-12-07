# All Go caches live inside the repo so nothing is written outside it.
export GOPATH     := $(CURDIR)/.cache/go
export GOMODCACHE := $(CURDIR)/.cache/go/mod
export GOCACHE    := $(CURDIR)/.cache/go-build
export GOTOOLCHAIN := local

.PHONY: run build test tidy fmt full migrate-status migrate-new migrate-down

run:
	go run ./cmd/passport

build:
	go build -o bin/passport ./cmd/passport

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
	exec ./bin/passport

# Database migrations (internal/store/migrations, applied automatically when
# the app starts). These use the sql-migrate command with dbconfig.yml.
DB_PATH ?= data/passport.db
export DB_PATH
SQL_MIGRATE := go run github.com/rubenv/sql-migrate/sql-migrate@v1.8.1

migrate-status:
	$(SQL_MIGRATE) status

# make migrate-new name=add_event_capacity
migrate-new:
	$(SQL_MIGRATE) new $(name)

# Undo the newest migration.
migrate-down:
	$(SQL_MIGRATE) down -limit=1
