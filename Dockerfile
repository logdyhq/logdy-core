# syntax=docker/dockerfile:1

# The image does not compile anything. `build_across` already produces a static
# binary for every target from the same commit, so the image just carries the one
# that matches its platform — which is what keeps a multi-arch build to seconds
# instead of compiling Go under QEMU for arm64 and arm/v7.
#
# The workflow builds the binaries into bin/ before this file runs and maps the
# arm/v7 target onto `logdy_linux_arm` (buildx reports linux/arm/v7 as TARGETARCH=arm).
FROM alpine:latest

ARG TARGETARCH

LABEL org.opencontainers.image.source="https://github.com/logdyhq/logdy-core"

COPY bin/logdy_linux_${TARGETARCH} /logdy

EXPOSE 8080
ENTRYPOINT ["/logdy", "--ui-ip", "0.0.0.0" ]
CMD [ "stdin" ]
