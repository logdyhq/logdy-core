# syntax=docker/dockerfile:1
# Demo container for `logdy service`: one box carrying several detectable log
# sources — nginx (real, running), pm2-style app logs, a mongodb-style JSON
# log, rsyslog-style auth lines and a custom app log — with `logdy service
# --auto` streaming all of them into the web UI.
#
#   make sources-demo
#   # then open http://localhost:8080 and the sources panel is full
#
# The Go binary is compiled from this checkout, so the demo always matches
# the sources it was built from.

FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/logdy .

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends nginx \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /out/logdy /usr/local/bin/logdy
COPY dev/sources-demo/etc/ /etc/
COPY dev/sources-demo/sources.d/ /etc/logdy/sources.d/
COPY dev/sources-demo/entrypoint.sh /entrypoint.sh
RUN chmod +x /entrypoint.sh \
    && mkdir -p /root/.pm2/logs /var/log/mongodb /srv/app /var/log/nginx
EXPOSE 8080
ENTRYPOINT ["/entrypoint.sh"]
