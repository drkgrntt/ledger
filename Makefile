all: build test

build:
	templ generate
	go build -o main ./cmd/api

test:
	templ generate
	go vet ./...
	go test ./...

run:
	templ generate
	go run ./cmd/api

# Live reload; needs github.com/air-verse/air on PATH.
watch:
	air

# The local development Postgres, not the app.
docker-run:
	docker compose -f docker-compose.dev.yml up -d

docker-down:
	docker compose -f docker-compose.dev.yml down

.PHONY: all build test run watch docker-run docker-down
