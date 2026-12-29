# A clan computer in one container, and the installer. The services are
# their own projects' images; their versions are those of
# cmd/setup/versions.env (a test keeps the two the same).
ARG CLAN_IMAGE=ghcr.io/interlinked-project/clan:sha-cc202fc
ARG PAGE_IMAGE=ghcr.io/interlinked-project/clan-fe:sha-56d3bd7
ARG CMS_IMAGE=ghcr.io/interlinked-project/cms:sha-2e8f867
ARG RELAY_IMAGE=ghcr.io/interlinked-project/web-relay:sha-53a1f08
ARG CALLS_IMAGE=ghcr.io/interlinked-project/calls:sha-639aad0

# built on the build machine's own processor, for the one asked for
FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS build
ARG TARGETOS TARGETARCH
ENV CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
RUN mkdir /out && go build -trimpath -o /out/ ./cmd/setup

FROM ${CLAN_IMAGE} AS clan
FROM ${CMS_IMAGE} AS cms
FROM ghcr.io/fatedier/frpc:v0.71.1 AS frpc
FROM caddy:2 AS caddy
# the relay's parts: the private gate, frp's server and the certificate program
FROM ${RELAY_IMAGE} AS relay
FROM ghcr.io/fatedier/frps:v0.71.1 AS frps
FROM goacme/lego:v4.21.0 AS lego
FROM ${CALLS_IMAGE} AS calls

FROM ${PAGE_IMAGE}
USER root
# coturn: the relay for calls
RUN apk add --no-cache ca-certificates coturn \
    && mkdir /data && chown 10001 /data
COPY --from=clan /usr/local/bin/operator /usr/local/bin/storage \
    /usr/local/bin/
COPY --from=cms /cms /usr/local/bin/cms
COPY --from=frpc /usr/bin/frpc /usr/local/bin/
COPY --from=caddy /usr/bin/caddy /usr/local/bin/
COPY --from=relay /gate /usr/local/bin/
COPY --from=frps /usr/bin/frps /usr/local/bin/
COPY --from=lego /lego /usr/local/bin/
# calls, for a relay to host
COPY --from=calls /calls /usr/local/bin/
COPY --from=build /out/setup /usr/local/bin/
# A hosted application runs as a user of its own, and only this program may
# start one. It alone can run this file: it carries the right to change user.
RUN apk add --no-cache libcap \
    && chown 10001 /usr/local/bin/setup && chmod 0500 /usr/local/bin/setup \
    && setcap cap_setuid,cap_setgid,cap_kill,cap_chown+ep \
        /usr/local/bin/setup
ENV HOME=/data
USER 10001
EXPOSE 8741 8750
CMD ["setup", "serve"]
