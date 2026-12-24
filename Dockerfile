FROM golang:1.26-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download
# Same version as the library in go.mod; a mismatch breaks generated code.
RUN go install github.com/a-h/templ/cmd/templ@v0.3.977

COPY . .
RUN templ generate
RUN CGO_ENABLED=0 go build -trimpath -o /out/ ./cmd/api ./cmd/createuser ./cmd/createorg

# The server image is used for its pg_dump. It must match the server's major
# version (13): a newer pg_dump writes backups that pg_restore 13 cannot read.
FROM postgres:13-alpine
RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -H appuser
WORKDIR /app
# Static files and migrations are embedded in the binaries.
COPY --from=build /out/api /out/createuser /out/createorg ./
USER appuser
ENTRYPOINT ["./api"]
