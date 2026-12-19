#!/usr/bin/env bash
# Set the Docker Hub repository's short description and full description (README.md).
# Docker Hub does not read these from the image; they are set through its API.
# Run by publish.sh after a push; run it by hand to fix or test the page on its own:
#
#   DOCKERHUB_USERNAME=you DOCKERHUB_TOKEN=... scripts/sync-dockerhub.sh [namespace/repo]
#
# The token needs "Read, Write, Delete" scope and the user must be an owner/admin of
# the organisation that owns the repository. Prints what Docker Hub answered at each step.
set -euo pipefail
cd "$(dirname "$0")/.."

REPO="${1:-${DOCKERHUB_IMAGE:-xerobi/time}}"
API="${DOCKERHUB_API:-https://hub.docker.com}"
SHORT="${DOCKERHUB_SHORT_DESCRIPTION:-NTP + NTS (RFC 8915) server on chrony, with multi-region NTS key sharing}"
USER_NAME="${DOCKERHUB_USERNAME:-}"
TOKEN="${DOCKERHUB_TOKEN:-}"

die() { echo "error: $*" >&2; exit 1; }
[ -n "$USER_NAME" ] && [ -n "$TOKEN" ] || die "set DOCKERHUB_USERNAME and DOCKERHUB_TOKEN"
command -v curl >/dev/null && command -v python3 >/dev/null || die "curl and python3 are required"
[ -f README.md ] || die "README.md not found"
[ "${#SHORT}" -le 100 ] || die "short description is ${#SHORT} characters; Docker Hub allows 100"
[ "$(wc -c < README.md)" -le 25000 ] || die "README.md is over Docker Hub's 25,000 byte limit"

OUT="$(mktemp)"; trap 'rm -f "$OUT"' EXIT
json() { python3 -c 'import json,sys; print(json.dumps(dict(zip(sys.argv[1::2], sys.argv[2::2]))))' "$@"; }
field() { python3 -c 'import json,sys
try: print(json.load(open(sys.argv[1])).get(sys.argv[2], ""))
except Exception: print("")' "$OUT" "$1"; }
call() { # call METHOD URL [auth-header] [json-body] -> prints HTTP status, body in $OUT
  local args=(-sS -o "$OUT" -w '%{http_code}' -X "$1" "$2" -H 'Content-Type: application/json')
  [ -n "${3:-}" ] && args+=(-H "Authorization: $3")
  [ -n "${4:-}" ] && args+=(-d "$4")
  curl "${args[@]}"
}

echo ">> repository: $REPO   (API: $API)"

# 1. get an API token. A personal access token works in place of the password.
AUTH=""
code="$(call POST "$API/v2/users/login" "" "$(json username "$USER_NAME" password "$TOKEN")")" || code=000
tok="$(field token)"
if [ "$code" = 200 ] && [ -n "$tok" ]; then
  AUTH="JWT $tok"; echo "   login ok (users/login)"
else
  echo "   users/login answered HTTP $code, trying auth/token"
  code="$(call POST "$API/v2/auth/token" "" "$(json identifier "$USER_NAME" secret "$TOKEN")")" || code=000
  tok="$(field access_token)"
  if [ "$code" = 200 ] && [ -n "$tok" ]; then
    AUTH="Bearer $tok"; echo "   login ok (auth/token)"
  else
    die "Docker Hub login failed (HTTP $code): $(head -c 300 "$OUT"). Check DOCKERHUB_USERNAME and that DOCKERHUB_TOKEN is a valid access token."
  fi
fi

# 2. set short + full description
BODY="$(python3 -c 'import json,sys; print(json.dumps({"description": sys.argv[1], "full_description": open("README.md", encoding="utf-8").read()}))' "$SHORT")"
code="$(call PATCH "$API/v2/repositories/$REPO/" "$AUTH" "$BODY")" || code=000
case "$code" in
  200) ;;
  401|403) die "Docker Hub refused the update (HTTP $code): $(head -c 300 "$OUT")
  -> the token needs 'Read, Write, Delete' scope, and '$USER_NAME' must be an owner/admin of the '${REPO%%/*}' organisation" ;;
  404)     die "repository '$REPO' not found or not visible to '$USER_NAME' (create it on Docker Hub first; check the namespace)" ;;
  *)       die "Docker Hub update failed (HTTP $code): $(head -c 300 "$OUT")" ;;
esac

# 3. read it back (public endpoint) so success is verified, not assumed
code="$(call GET "$API/v2/repositories/$REPO/")" || code=000
[ "$code" = 200 ] || die "update returned 200 but reading the repository back failed (HTTP $code)"
got_short="$(field description)"
got_len="$(python3 -c 'import json,sys; print(len(json.load(open(sys.argv[1])).get("full_description","")))' "$OUT")"
[ "$got_short" = "$SHORT" ] || die "short description did not stick (Docker Hub shows: '$got_short')"
[ "$got_len" -gt 100 ] || die "full description did not stick (Docker Hub shows $got_len characters)"
echo ">> Docker Hub page updated: https://hub.docker.com/r/$REPO"
echo "   short : $got_short"
echo "   readme: $got_len characters"
