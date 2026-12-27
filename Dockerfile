# The released image: ghcr.io/dufeut/scalars-db (.github/workflows/release.yml).
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X main.release=$VERSION" -o /scalars-db ./cmd/scalars-db

# static has the CA certificates that sslmode=verify-full needs, and no shell.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /scalars-db /usr/local/bin/scalars-db
COPY LICENSE /LICENSE
WORKDIR /work
ENTRYPOINT ["scalars-db"]
