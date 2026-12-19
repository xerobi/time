#!/usr/bin/env bash
# Cut a release: pick the next version from the latest git tag, update the changelog,
# tag, and push. Pushing the tag starts the "Publish image" workflow (Docker Hub + GHCR).
#
#   scripts/release.sh patch            show what would happen (dry run)
#   scripts/release.sh patch --push     do it   (also: minor, major, or an explicit X.Y.Z)
#
#   --tag-only   only create and push the tag; do not commit a changelog update
#                (use this when `main` is protected and does not accept direct pushes)
#   --branch B   release from branch B instead of main
set -euo pipefail
cd "$(dirname "$0")/.."

WHAT="${1:-}"; [ -n "$WHAT" ] || { sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; exit 2; }
shift
PUSH=0 TAG_ONLY=0 BRANCH="${RELEASE_BRANCH:-main}"
while [ $# -gt 0 ]; do
  case "$1" in
    --push) PUSH=1 ;;
    --tag-only) TAG_ONLY=1 ;;
    --branch) BRANCH="${2:?--branch needs a value}"; shift ;;
    *) echo "error: unknown option $1" >&2; exit 2 ;;
  esac
  shift
done

die() { echo "error: $*" >&2; exit 1; }

if [[ "$WHAT" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then VERSION="$WHAT"; else VERSION="$(scripts/version.sh next "$WHAT")"; fi
LATEST="$(scripts/version.sh current)"   # also fetches tags
TAG="v$VERSION"

[ "$(git rev-parse --abbrev-ref HEAD)" = "$BRANCH" ] || die "not on $BRANCH (use --branch to release from another branch)"
[ -z "$(git status --porcelain)" ] || die "working tree has uncommitted changes"
git fetch --quiet origin "$BRANCH"
[ "$(git rev-parse HEAD)" = "$(git rev-parse "origin/$BRANCH")" ] || die "$BRANCH is not in sync with origin/$BRANCH (pull or push first)"
git rev-parse -q --verify "refs/tags/$TAG" >/dev/null && die "tag $TAG already exists"

if [ "$LATEST" != none ]; then
  N="$(git rev-list --count "v$LATEST"..HEAD)"
  [ "$N" -gt 0 ] || die "no commits since v$LATEST: nothing to release"
  RANGE="v$LATEST..HEAD"
else
  RANGE="HEAD"
fi

echo "release   : $TAG   (latest was ${LATEST/none/none yet})"
echo "branch    : $BRANCH @ $(git rev-parse --short HEAD)"
echo "changes   :"
git log --no-merges --pretty='  - %s' "$RANGE" | head -30
echo

if [ "$PUSH" = 0 ]; then
  echo "dry run. To release: scripts/release.sh $WHAT --push"
  exit 0
fi

if [ "$TAG_ONLY" = 0 ] && [ -f CHANGELOG.md ] && grep -q '^## Unreleased' CHANGELOG.md; then
  DATE="$(date -u +%F)"
  awk -v v="$VERSION" -v d="$DATE" '
    /^## Unreleased/ && !done { print "## Unreleased\n\n## " v " - " d; done=1; next } { print }' CHANGELOG.md > CHANGELOG.md.new
  mv CHANGELOG.md.new CHANGELOG.md
  git add CHANGELOG.md
  git commit -q -m "release $TAG"
  echo "changelog updated and committed"
fi

git tag -a "$TAG" -m "Release $TAG"
git push --atomic origin "HEAD:refs/heads/$BRANCH" "refs/tags/$TAG" 2>/dev/null \
  || { [ "$TAG_ONLY" = 1 ] && git push origin "refs/tags/$TAG"; } \
  || die "push failed. If $BRANCH is protected, re-run with --tag-only"

echo
echo "pushed $TAG. The Publish image workflow is now building:"
URL="$(git remote get-url origin)"
case "$URL" in
  git@github.com:*|https://github.com/*) echo "  https://github.com/$(echo "$URL" | sed -E 's#(git@github.com:|https://github.com/)##; s#\.git$##')/actions" ;;
esac
