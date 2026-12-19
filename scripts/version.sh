#!/usr/bin/env bash
# Shows the latest released version (from git tags) and what the next one would be.
#
#   scripts/version.sh                 summary: latest, next patch/minor/major, commits since
#   scripts/version.sh current         latest version, e.g. 1.4.2 ("none" if no release yet)
#   scripts/version.sh next patch      next version, e.g. 1.4.3   (also: minor, major)
set -euo pipefail
cd "$(dirname "$0")/.."
git rev-parse --git-dir >/dev/null 2>&1 || { echo "error: not a git repository" >&2; exit 1; }

if git remote get-url origin >/dev/null 2>&1; then
  git fetch --tags --quiet origin 2>/dev/null || echo "warning: could not reach origin, using local tags" >&2
fi

# Newest stable semver tag (prereleases like v1.5.0-rc.1 are ignored).
LATEST_TAG="$(git tag --list 'v[0-9]*.[0-9]*.[0-9]*' --sort=-v:refname | { grep -Ev -- '-' || true; } | head -1)"
CURRENT="${LATEST_TAG#v}"; CURRENT="${CURRENT:-none}"

bump() { # bump LEVEL -> prints next version
  local v="${CURRENT/none/0.0.0}" major minor patch
  IFS=. read -r major minor patch <<<"$v"
  case "$1" in
    major) echo "$((major + 1)).0.0" ;;
    minor) echo "$major.$((minor + 1)).0" ;;
    patch) echo "$major.$minor.$((patch + 1))" ;;
    *) echo "error: bump level must be patch, minor or major (got '$1')" >&2; exit 2 ;;
  esac
}

case "${1:-summary}" in
  current) echo "$CURRENT" ;;
  next)    bump "${2:?usage: version.sh next patch|minor|major}" ;;
  summary)
    echo "latest release : ${LATEST_TAG:-none}"
    if [ -n "$LATEST_TAG" ]; then
      echo "commits since  : $(git rev-list --count "$LATEST_TAG"..HEAD)"
    fi
    echo "next patch     : $(bump patch)   (fixes, docs, dependency updates)"
    echo "next minor     : $(bump minor)   (new features, backwards compatible)"
    echo "next major     : $(bump major)   (breaking changes)"
    ;;
  *) echo "usage: version.sh [current | next patch|minor|major]" >&2; exit 2 ;;
esac
