# syntax=docker/dockerfile:1
FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}" -o /out/newsfeed ./cmd/newsfeed \
 && mkdir -p /out/data

# Static binary on distroless: no shell, no package manager, runs as non-root (65532).
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/newsfeed /newsfeed
COPY --from=build --chown=65532:65532 /out/data /data
ENV NEWSFEED_DATA=/data NEWSFEED_ADDR=:8080
VOLUME /data
EXPOSE 8080
USER 65532:65532
HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 CMD ["/newsfeed", "healthcheck"]
ENTRYPOINT ["/newsfeed"]
