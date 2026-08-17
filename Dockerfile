# syntax=docker/dockerfile:1

# Build stage: compile a static, stripped binary for the requested target
# architecture. Building on $BUILDPLATFORM and cross-compiling via GOARCH keeps
# native build speed while supporting amd64 and arm64 outputs.
FROM --platform=$BUILDPLATFORM golang:1.26 AS builder
ARG TARGETOS=linux
ARG TARGETARCH=amd64
WORKDIR /src
COPY go.mod ./
RUN go mod download
COPY . .
RUN mkdir -p /workout && chown -R 65532:65532 /workout
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags="-s -w" -o /out/evanalysis ./cmd/evanalysis

# Runtime stage: minimal distroless image, no shell, runs as non-root. Only the
# compiled binary, the bundled example dataset and a writable output directory
# are present. This is a local CLI tool, not a networked service, so no port is
# exposed.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/evanalysis /usr/local/bin/evanalysis
COPY --from=builder --chown=65532:65532 /workout /workout
COPY examples /data/examples
USER nonroot:nonroot
ENTRYPOINT ["/usr/local/bin/evanalysis", "-data", "/data/examples", "-out", "/workout/out"]
