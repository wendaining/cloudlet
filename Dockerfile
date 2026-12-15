FROM golang:1.27.5-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS toolchain

# Use Debian's Git and its HTTP transport without shipping a shell, compiler
# or package manager. Resolve the runtime libraries for the target architecture.
FROM toolchain AS git-runtime
WORKDIR /
RUN set -eu; \
    mkdir /runtime; \
    cp -a --parents /usr/bin/git /usr/lib/git-core/git-remote-http /usr/lib/git-core/git-remote-https \
        /usr/share/git-core/templates /etc/ssl/certs/ca-certificates.crt /runtime; \
    ldd /usr/bin/git /usr/lib/git-core/git-remote-http > /tmp/git-libs; \
    awk '$2 == "=>" && $3 ~ /^\// { print $3 } $1 ~ /^\// && NF == 2 { print $1 }' /tmp/git-libs > /tmp/git-paths; \
    sort -u /tmp/git-paths -o /tmp/git-paths; \
    xargs -r cp -L --parents -t /runtime < /tmp/git-paths

FROM toolchain AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=secret,id=GOPROXY,env=GOPROXY go mod download && go mod verify
COPY cmd ./cmd
COPY internal ./internal
COPY pkg ./pkg
COPY migrations ./migrations
ARG VERSION=dev
ARG COMMIT=unknown
ARG GOMAXPROCS
ARG GOMEMLIMIT
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X github.com/wendaining/cloudlet/internal/version.Version=${VERSION} -X github.com/wendaining/cloudlet/internal/version.Commit=${COMMIT}" -o /out/cloudlet-server ./cmd/server \
    && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X github.com/wendaining/cloudlet/internal/version.Version=${VERSION} -X github.com/wendaining/cloudlet/internal/version.Commit=${COMMIT}" -o /out/cloudlet ./cmd/cloudlet

FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
LABEL org.opencontainers.image.source="https://github.com/wendaining/cloudlet"
LABEL org.opencontainers.image.licenses="Apache-2.0"
WORKDIR /app
COPY --from=git-runtime /runtime/ /
COPY --from=build /out/cloudlet-server /app/cloudlet-server
COPY --from=build /out/cloudlet /app/cloudlet
COPY configs/container.json /app/config.json
EXPOSE 8080 8081
HEALTHCHECK --interval=10s --timeout=3s --start-period=3s --retries=3 CMD ["/app/cloudlet", "health", "--endpoint", "http://127.0.0.1:8080"]
ENTRYPOINT ["/app/cloudlet-server"]
CMD ["-config", "/app/config.json"]
