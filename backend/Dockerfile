# The whole backend: one static binary that runs as `luxora migrate | api | worker | standins`.
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
  CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /luxora ./cmd/luxora

# Alpine rather than an empty image: it brings the certificates for calls to Google, Clio and
# the AI provider, and the small tools the health checks in compose.yaml use.
FROM alpine:3.23
COPY --from=build /luxora /usr/local/bin/luxora
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["luxora"]
CMD ["api"]
