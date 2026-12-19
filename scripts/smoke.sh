#!/usr/bin/env bash
# End-to-end smoke test of a built image, run with the same hardening flags we
# recommend to users (read-only rootfs, all capabilities dropped except what is needed).
#
#   scripts/smoke.sh [image]        default image: xerobi/time:dev
set -euo pipefail

IMAGE="${1:-xerobi/time:dev}"
NAME="xerobi-time-smoke-$$"
NTP_PORT=11123
NTS_PORT=14460

cleanup() { docker logs "$NAME" 2>&1 | tail -40 || true; docker rm -f "$NAME" >/dev/null 2>&1 || true; }
trap cleanup EXIT

echo ">> starting $IMAGE"
docker run -d --name "$NAME" \
  --read-only --tmpfs /run --tmpfs /tmp \
  --cap-drop ALL --cap-add NET_BIND_SERVICE --cap-add SETUID --cap-add SETGID --cap-add CHOWN --cap-add KILL \
  --security-opt no-new-privileges:true \
  -e TIME_DEV=true -e TIME_HOSTNAME=localhost \
  -p "$NTP_PORT:123/udp" -p "127.0.0.1:$NTS_PORT:4460/tcp" \
  "$IMAGE" >/dev/null

echo ">> waiting for NTS-KE to come up"
for _ in $(seq 1 30); do
  if echo | openssl s_client -connect "127.0.0.1:$NTS_PORT" -alpn ntske/1 -tls1_3 2>/dev/null | grep -q "ALPN protocol: ntske/1"; then
    ok=1; break
  fi
  sleep 1
done
[ "${ok:-0}" = 1 ] || { echo "NTS-KE did not come up"; exit 1; }
echo "   NTS-KE answers with ALPN ntske/1 over TLS 1.3"

echo ">> NTP over UDP"
"$(dirname "$0")/ntpcheck.py" 127.0.0.1 "$NTP_PORT"

echo ">> chronyd runs unprivileged"
docker top "$NAME" -eo user,args | grep -E '_chrony .*chronyd' | head -1
docker exec "$NAME" timed version

echo ">> metrics endpoint"
docker exec "$NAME" bash -c 'exec 3<>/dev/tcp/127.0.0.1/9123; printf "GET /metrics HTTP/1.0\r\n\r\n" >&3; cat <&3' | grep -q xerobi_time_chronyd_up
echo "   /metrics serves xerobi_time_* series"

if docker logs "$NAME" 2>&1 | grep -qi 'level=ERROR'; then
  echo "errors in log"; exit 1
fi
echo "smoke test passed"
