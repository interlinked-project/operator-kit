#!/usr/bin/env bash
# Starts the built image the way the README says and checks that it runs, so
# that an image that does not start is never published.
#   usage: start-check.sh IMAGE
set -euo pipefail

name=kit-start-check
trap 'docker rm -fv "$name" >/dev/null 2>&1 || true' EXIT

fail() {
  echo "FAILED: $*"
  docker logs "$name" 2>&1 | tail -50
  exit 1
}

answers() {
  for _ in $(seq 60); do
    if curl -fsS -m 5 http://127.0.0.1:8750/state 2>/dev/null |
      grep '"computer":"G' >/dev/null; then
      return 0
    fi
    sleep 1
  done
  return 1
}

docker run -d --name "$name" -v /data \
  -p 127.0.0.1:8750:8750 "$1" >/dev/null
answers || fail "the page did not answer"
curl -fsS -m 5 http://127.0.0.1:8750/ | grep -i '<title>' >/dev/null ||
  fail "the settings page is not served"

# the right to start an application as a user of its own:
# chown, kill, setgid and setuid
docker exec "$name" grep -q '^CapEff:.*00000000000000e1$' /proc/1/status ||
  fail "the kit cannot wall applications off"

for program in operator storage cms node caddy frpc frps gate lego calls \
  turnserver; do
  docker exec "$name" sh -c "command -v $program" >/dev/null ||
    fail "$program is missing"
done

# a second start reads what the first one wrote
docker restart "$name" >/dev/null
answers || fail "the page did not answer after a restart"
echo "the image starts"
