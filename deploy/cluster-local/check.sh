#!/usr/bin/env bash
# Verifies that every node of the local cluster holds the same NTS cookie keys.
set -euo pipefail
cd "$(dirname "$0")"

sum() { docker compose exec -T "$1" sha256sum /var/lib/chrony/ntskeys | cut -c1-16; }

echo "waiting for keys to converge..."
for _ in $(seq 1 30); do
  a=$(sum node1 2>/dev/null || true); b=$(sum node2 2>/dev/null || true); c=$(sum node3 2>/dev/null || true)
  if [ -n "$a" ] && [ "$a" = "$b" ] && [ "$a" = "$c" ]; then
    echo "OK: all nodes share NTS keys ($a)"
    for p in 14461 14462 14463; do
      echo | openssl s_client -connect "127.0.0.1:$p" -alpn ntske/1 -tls1_3 2>/dev/null | grep -q "ALPN protocol: ntske/1" \
        && echo "NTS-KE on :$p answers" || { echo "NTS-KE on :$p is not answering"; exit 1; }
    done
    exit 0
  fi
  sleep 2
done
echo "FAILED: keys did not converge"; echo "node1=$a node2=$b node3=$c"
docker compose logs --tail=20 node1 node2 node3
exit 1
