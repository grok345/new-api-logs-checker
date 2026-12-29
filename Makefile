VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
DEV_DSN  ?= checker_ro:checker_ro_dev@tcp(127.0.0.1:13306)/new-api

.PHONY: all web build test vet docker dev-db mockgen dev dev-mock clean

all: web build

web:
	cd web && npm ci && npm run build

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o bin/checker ./cmd/checker

test:
	go test ./...

vet:
	go vet ./...

docker:
	docker build --build-arg VERSION=$(VERSION) -t new-api-logs-checker:$(VERSION) .

# ---- local development (never touches production) ----
dev-db:            ## start an empty MySQL 8.2 on 127.0.0.1:13306
	docker compose -f docker-compose.dev.yml up -d

mockgen:           ## create new-api tables + read-only user, insert 6h history, then live traffic
	go run ./tools/mockgen -dsn 'root:devroot@tcp(127.0.0.1:13306)/new-api' -history 6h -rpm 600

dev:               ## run the checker against the dev MySQL
	SOURCE_DSN='$(DEV_DSN)' DATA_DIR=./data CONFIG_DIR=./data/config LISTEN_ADDR=127.0.0.1:18090 BASE_PATH=/c-dev/ \
	ADMIN_PASSWORD=devpassword SECRET_KEY=dev go run ./cmd/checker

dev-mock:          ## run the checker with the built-in mock source (no MySQL needed)
	SOURCE_DSN='mock://?rpm=600&days=3' DATA_DIR=./data CONFIG_DIR=./data/config LISTEN_ADDR=127.0.0.1:18090 BASE_PATH=/c-dev/ \
	ADMIN_PASSWORD=devpassword SECRET_KEY=dev go run ./cmd/checker

clean:
	rm -rf bin data
