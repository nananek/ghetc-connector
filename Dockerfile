# syntax=docker/dockerfile:1

FROM golang:1.27.5 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux go build -trimpath \
      -ldflags="-s -w -X main.version=${VERSION}" \
      -o /out/ghetc-connector ./cmd/ghetc-connector \
    && mkdir -p /out/state

FROM gcr.io/distroless/static:nonroot
COPY --from=build /out/ghetc-connector /app
COPY --from=build --chown=65532:65532 /out/state /var/lib/ghetc-connector
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/app"]
CMD ["serve"]
