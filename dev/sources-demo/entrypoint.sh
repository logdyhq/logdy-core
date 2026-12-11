#!/usr/bin/env bash
#
# Starts the demo workloads and then logdy itself. Every source here is real
# enough for the descriptors to detect, resolve and parse:
#
#   nginx       real server, access + error logs in /var/log/nginx
#   pm2         app streams in ~/.pm2/logs/<app>-{out,error}.log (truncation-
#               style writer included: the out log is truncated periodically,
#               exactly what pm2 does on flush)
#   mongodb     JSON lines in /var/log/mongodb/mongod.log (path resolved from
#               /etc/mongod.conf)
#   rsyslog     TraditionalFileFormat lines in /var/log/auth.log (no <PRI>,
#               which is what on-disk syslog files look like)
#   custom-app  JSON lines in /srv/app/app.log, detected through the
#               descriptor in /etc/logdy/sources.d/
set -euo pipefail

# nginx: real access + error logs
nginx

mkdir -p /root/.pm2/logs /var/log/mongodb /srv/app
: > /root/.pm2/logs/api-out.log
: > /root/.pm2/logs/api-error.log
: > /var/log/mongodb/mongod.log
: > /var/log/auth.log
: > /srv/app/app.log

# pm2-style stdout stream; truncates itself every ~30s like pm2's flush
(
  n=0
  while :; do
    echo "$(date -Is) [api] handled GET /api/items/$(shuf -i 1-9999 -n 1) in $(shuf -i 2-90 -n 1)ms" >> /root/.pm2/logs/api-out.log
    n=$((n+1))
    if [ "$n" -ge 15 ]; then : > /root/.pm2/logs/api-out.log; n=0; fi
    sleep 2
  done
) &

# pm2-style error stream
(
  while :; do
    echo "$(date -Is) ERROR upstream timeout contacting payments: ETIMEDOUT after 5000ms" >> /root/.pm2/logs/api-error.log
    sleep 17
  done
) &

# mongodb-style JSON log (t.$date / s severity / ctx), path from mongod.conf
(
  while :; do
    printf '{"t":{"$date":"%s"},"s":"%s","c":"NETWORK","id":22943,"ctx":"listener","msg":"Connection accepted","attr":{"remote":"203.0.113.5:%d"}}\n' \
      "$(date -u +%Y-%m-%dT%H:%M:%S.000+00:00)" \
      "$(shuf -e I I I W E -n 1)" \
      "$(shuf -i 40000-65000 -n 1)" >> /var/log/mongodb/mongod.log
    sleep 5
  done
) &

# rsyslog-style auth lines, TraditionalFileFormat (no <PRI> prefix)
(
  while :; do
    echo "$(date '+%b %e %H:%M:%S') web01 sshd[$((RANDOM%30000+1000))]: Accepted password for deploy from 203.0.113.$((RANDOM%250+1)) port $((RANDOM%20000+40000)) ssh2" >> /var/log/auth.log
    sleep 7
  done
) &

# custom app log, detected through /etc/logdy/sources.d/custom-app.yaml
(
  while :; do
    echo "{\"ts\":\"$(date -u +%Y-%m-%dT%H:%M:%SZ)\",\"level\":\"$(shuf -e info info info warn error -n 1)\",\"msg\":\"worker heartbeat\",\"job\":$((RANDOM%100))}" >> /srv/app/app.log
    sleep 3
  done
) &

# A remote bind needs credentials for the read API that serves the UI its
# rows; the UI password unlocks it (the web UI asks for it on first load —
# the password is "demo").
exec logdy service --auto --ui-ip 0.0.0.0 --ui-pass demo --port 8080
