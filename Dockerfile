# The installer: it writes what a computer needs to run a clan's services.
# The services themselves are their own projects' images.
# built on the build machine's own processor, for the one asked for
FROM --platform=$BUILDPLATFORM golang:1.25-alpine AS build
ARG TARGETOS TARGETARCH
ENV CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
RUN mkdir /out && go build -trimpath -o /out/ ./cmd/setup

FROM alpine:3.22
RUN apk add --no-cache ca-certificates
COPY --from=build /out/setup /usr/local/bin/
CMD ["setup", "-h"]
