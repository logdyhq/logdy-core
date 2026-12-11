# syntax=docker/dockerfile:1

FROM golang:1-alpine AS builder

# For available labels, see OCI Annotations Spec docs:
# https://specs.opencontainers.org/image-spec/annotations/#pre-defined-annotation-keys
LABEL org.opencontainers.image.source="https://github.com/logdyhq/logdy-core"

WORKDIR /go/src/logdy-core/
COPY ./ /go/src/logdy-core/

# One build, with the module and build caches mounted. This used to be
# `go build -x -v && go install -x -v && go clean -v`: three compilations per
# platform under QEMU, and `go clean` throwing the cache away at the end, which is
# what made a release's multi-arch image build hang for tens of minutes.
RUN \
  --mount=type=cache,mode=0755,target=/root/.cache/go-build/ \
  --mount=type=cache,mode=0755,target=/go/pkg/mod/cache/ \
  go build -trimpath -o /go/bin/logdy-core .

FROM alpine:latest

COPY --from=builder /go/bin/logdy-core /logdy

EXPOSE 8080
ENTRYPOINT ["/logdy", "--ui-ip", "0.0.0.0" ]
CMD [ "stdin" ]
