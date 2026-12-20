FROM golang:1.26-alpine AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download
# Same version as the library in go.mod; a mismatch breaks generated code.
RUN go install github.com/a-h/templ/cmd/templ@v0.3.977

COPY . .
RUN templ generate
RUN CGO_ENABLED=0 go build -trimpath -o /out/ ./cmd/api ./cmd/createuser

FROM alpine:3.22
# postgresql-client provides pg_dump for backups.
RUN apk add --no-cache ca-certificates tzdata postgresql-client \
    && adduser -D -H appuser
WORKDIR /app
# Static files and migrations are embedded in the binaries.
COPY --from=build /out/api /out/createuser ./
USER appuser
ENTRYPOINT ["./api"]
