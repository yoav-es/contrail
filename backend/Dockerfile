# Build stage: compile static Go binaries.
ARG GO_VERSION=1.27
FROM golang:${GO_VERSION}-alpine AS build
WORKDIR /src

# Download dependencies first so this layer is cached between code changes.
COPY go.mod go.sum ./
RUN go mod download

COPY . .
# BUILD_ID ends up in the API's ETags (pass the git commit:
# --build-arg BUILD_ID=$(git rev-parse --short HEAD)); "dev" by default.
ARG BUILD_ID=dev
# CGO_ENABLED=0 gives fully static binaries that run on an empty base image.
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.buildID=${BUILD_ID}" -o /out/api ./cmd/api \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/migrate ./cmd/migrate \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/importer ./cmd/importer \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/poller ./cmd/poller
# The runtime image has no shell to mkdir with, so the importer's data
# directory is created here and copied with nonroot ownership. A named volume
# mounted at /data starts as a copy of it, so the importer can write there.
RUN mkdir -p /out/data

# Runtime stage: distroless static = no shell, no package manager, runs as non-root.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/api /out/migrate /out/importer /out/poller /
COPY --from=build --chown=nonroot:nonroot /out/data /data
USER nonroot:nonroot
# 8080: the API; 9091: API metrics (METRICS_ADDR); 9092: poller metrics
# (POLLER_METRICS_ADDR). The metrics ports are internal only.
EXPOSE 8080 9091 9092
ENTRYPOINT ["/api"]
