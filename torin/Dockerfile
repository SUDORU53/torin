# TORIN production image — multi-stage build.
# Final image contains only the static binary; no toolchain, no source.

FROM golang:1.27-alpine AS build
WORKDIR /src

COPY go.mod go.sum* ./
RUN go mod download

COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux \
    go build -trimpath \
    -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/torin ./cmd/torin

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/torin /torin

# Health listener is internal-only; do not publish beyond the compose network
# unless fronted by infrastructure that enforces access control.
EXPOSE 8080

USER nonroot:nonroot
ENTRYPOINT ["/torin"]
