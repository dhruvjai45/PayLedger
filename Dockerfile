FROM golang:1.23-bookworm AS build
RUN apt-get update && apt-get install -y --no-install-recommends gcc pkg-config libsqlite3-dev libpq-dev && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=1 go test -race ./... && CGO_ENABLED=1 go build -trimpath -ldflags='-s -w' -o /out/payledger ./cmd/payledger
FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends libsqlite3-0 libpq5 ca-certificates && rm -rf /var/lib/apt/lists/* && useradd -r -u 10001 -m app
WORKDIR /app
COPY --from=build /out/payledger /usr/local/bin/payledger
COPY web ./web
USER app
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/payledger"]
