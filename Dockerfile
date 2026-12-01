# tacet as a tiny image to copy into other images or CI jobs:
#
#   COPY --from=ghcr.io/nema-im/tacet:0.1 /usr/local/bin/tacet /usr/local/bin/tacet
#
# Static binary: runs on Alpine, Debian, Ubuntu alike. The image carries CA
# certificates so it can also be run on its own (`docker run ... tacet ls op://`).
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
      -ldflags "-s -w -X github.com/nema-im/tacet/internal/cli.Version=${VERSION}" \
      -o /out/tacet ./cmd/tacet

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/tacet /usr/local/bin/tacet
ENTRYPOINT ["/usr/local/bin/tacet"]
