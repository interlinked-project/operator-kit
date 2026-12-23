# The installer: it writes what a computer needs to run a clan's services.
# The services themselves are their own projects' images.
FROM golang:1.25-alpine AS build
ENV CGO_ENABLED=0 GOBIN=/out
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
RUN go install -trimpath ./cmd/setup

FROM alpine:3.22
RUN apk add --no-cache ca-certificates
COPY --from=build /out/setup /usr/local/bin/
CMD ["setup", "-h"]
