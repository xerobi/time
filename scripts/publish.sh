#!/usr/bin/env bash
# Manually build and publish xerobi/time to Docker Hub and GitHub Container Registry.
# The normal path is the "Publish image" GitHub workflow (push a vX.Y.Z tag); use this
# when you need to release from your own machine. See docs/releasing.md.
#
#   scripts/publish.sh --version 1.2.3            # dry run: checks + local build + sanity test, pushes nothing
#   scripts/publish.sh --version 1.2.3 --push     # multi-arch build and push to both registries
#   scripts/publish.sh --edge --push              # push the moving "edge" tag
#
# Credentials (only needed with --push; otherwise an existing `docker login` is used):
#   DOCKERHUB_USERNAME + DOCKERHUB_TOKEN   Docker Hub access token (Read & Write)
#   GHCR_USER + GHCR_TOKEN                 GitHub PAT with write:packages
#                                          (defaults: `gh api user` and `gh auth token` if gh is logged in)
set -euo pipefail

DOCKERHUB_IMAGE="${DOCKERHUB_IMAGE:-xerobi/time}"
GHCR_IMAGE="${GHCR_IMAGE:-ghcr.io/xerobi/time}"
PLATFORMS="${PLATFORMS:-linux/amd64,linux/arm64,linux/arm/v7}"
BUILDER="xerobi-time-builder"

VERSION="" BUMP="" EDGE=0 PUSH=0 LATEST=1 TESTS=1 SIGN=1 GIT_TAG=0 DIRTY=0 README=1 REGISTRIES="both"

die()  { echo "error: $*" >&2; exit 1; }
info() { echo ">> $*"; }
usage() { sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; cat <<'USAGE'

Options:
  --version X.Y.Z     release version (semver; prereleases like 1.2.3-rc.1 never get latest/major/minor tags)
  --bump LEVEL        instead of --version: next version after the latest git tag (patch | minor | major)
  --edge              publish the moving "edge" tag instead of a version
  --push              really push (default is a dry run)
  --registry R        dockerhub | ghcr | both (default both)
  --platforms LIST    default linux/amd64,linux/arm64,linux/arm/v7
  --no-latest         do not move the "latest" tag
  --skip-tests        skip go vet / go test
  --no-sign           skip cosign signing
  --no-readme         do not update the Docker Hub repository description from README.md
  --git-tag           after a successful push, create and push the git tag vX.Y.Z
  --allow-dirty       allow uncommitted changes (not for real releases)
USAGE
}

while [ $# -gt 0 ]; do
  case "$1" in
    --version) [ -n "${2:-}" ] && [[ "$2" != --* ]] || die "--version needs a value, e.g. --version 1.2.3"; VERSION="$2"; shift 2 ;;
    --bump) [ -n "${2:-}" ] || die "--bump needs patch, minor or major"; BUMP="$2"; shift 2 ;;
    --edge) EDGE=1; shift ;;
    --push) PUSH=1; shift ;;
    --registry) [ -n "${2:-}" ] || die "--registry needs a value (dockerhub|ghcr|both)"; REGISTRIES="$2"; shift 2 ;;
    --platforms) [ -n "${2:-}" ] || die "--platforms needs a value"; PLATFORMS="$2"; shift 2 ;;
    --no-latest) LATEST=0; shift ;;
    --skip-tests) TESTS=0; shift ;;
    --no-sign) SIGN=0; shift ;;
    --no-readme) README=0; shift ;;
    --git-tag) GIT_TAG=1; shift ;;
    --allow-dirty) DIRTY=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) usage >&2; die "unknown option $1" ;;
  esac
done

cd "$(dirname "$0")/.."
command -v docker >/dev/null || die "docker is required"
docker buildx version >/dev/null 2>&1 || die "docker buildx is required"

if [ -n "$BUMP" ]; then
  [ -z "$VERSION" ] || die "use either --version or --bump"
  VERSION="$(scripts/version.sh next "$BUMP")"
  echo ">> --bump $BUMP: next version after the latest tag is $VERSION"
fi

# ---- tags -------------------------------------------------------------------
TAGS=()
if [ "$EDGE" = 1 ]; then
  [ -z "$VERSION" ] || die "use either --edge or --version"
  VERSION="edge"
  TAGS=(edge)
else
  [ -n "$VERSION" ] || { usage >&2; die "--version X.Y.Z (or --edge) is required"; }
  VERSION="${VERSION#v}"
  [[ "$VERSION" =~ ^([0-9]+)\.([0-9]+)\.([0-9]+)(-[0-9A-Za-z.-]+)?$ ]] || die "'$VERSION' is not a semantic version (X.Y.Z)"
  MAJOR="${BASH_REMATCH[1]}" MINOR="${BASH_REMATCH[2]}" PRE="${BASH_REMATCH[4]:-}"
  TAGS=("$VERSION")
  if [ -z "$PRE" ]; then
    TAGS+=("$MAJOR.$MINOR")
    [ "$MAJOR" != 0 ] && TAGS+=("$MAJOR")
    [ "$LATEST" = 1 ] && TAGS+=(latest)
  fi
fi

IMAGES=()
case "$REGISTRIES" in
  dockerhub) IMAGES=("$DOCKERHUB_IMAGE") ;;
  ghcr)      IMAGES=("$GHCR_IMAGE") ;;
  both)      IMAGES=("$DOCKERHUB_IMAGE" "$GHCR_IMAGE") ;;
  *) die "--registry must be dockerhub, ghcr or both" ;;
esac
TAG_ARGS=()
for img in "${IMAGES[@]}"; do for t in "${TAGS[@]}"; do TAG_ARGS+=(-t "$img:$t"); done; done

# ---- preflight --------------------------------------------------------------
COMMIT="$(git rev-parse --short=12 HEAD 2>/dev/null || echo none)"
if [ "$DIRTY" = 0 ] && [ -n "$(git status --porcelain 2>/dev/null)" ]; then
  die "working tree has uncommitted changes (commit them, or pass --allow-dirty for a dry run)"
fi
if [ "$PUSH" = 1 ] && [ "$EDGE" = 0 ] && [ "$(git rev-parse --abbrev-ref HEAD 2>/dev/null)" != "main" ]; then
  echo "warning: releasing from a branch other than main" >&2
fi
if [ "$PUSH" = 1 ] && [ "$EDGE" = 0 ] && git rev-parse -q --verify "refs/tags/v$VERSION" >/dev/null 2>&1; then
  [ "$(git rev-list -n1 "v$VERSION")" = "$(git rev-parse HEAD)" ] || die "tag v$VERSION exists but does not point at HEAD"
fi

info "version : $VERSION  (commit $COMMIT)"
info "tags    : ${TAGS[*]}"
info "images  : ${IMAGES[*]}"
info "mode    : $([ "$PUSH" = 1 ] && echo "PUSH ($PLATFORMS)" || echo "dry run (host platform, nothing pushed)")"

if [ "$TESTS" = 1 ]; then
  if command -v go >/dev/null; then
    info "running tests"
    go vet ./... && go test -race ./...
  else
    echo "warning: go not found, skipping tests" >&2
  fi
fi

# ---- dry run ----------------------------------------------------------------
if [ "$PUSH" = 0 ]; then
  info "building for the host platform"
  docker build --build-arg "VERSION=$VERSION" --build-arg "COMMIT=$COMMIT" -t "xerobi/time:dryrun-$VERSION" .
  info "sanity check"
  docker run --rm "xerobi/time:dryrun-$VERSION" version
  info "dry run OK. Re-run with --push to publish."
  exit 0
fi

# ---- logins -----------------------------------------------------------------
login_hub() {
  if [ -n "${DOCKERHUB_USERNAME:-}" ] && [ -n "${DOCKERHUB_TOKEN:-}" ]; then
    echo "$DOCKERHUB_TOKEN" | docker login -u "$DOCKERHUB_USERNAME" --password-stdin >/dev/null
    info "logged in to Docker Hub as $DOCKERHUB_USERNAME"
  else
    grep -q 'index.docker.io' "${DOCKER_CONFIG:-$HOME/.docker}/config.json" 2>/dev/null \
      || die "not logged in to Docker Hub: set DOCKERHUB_USERNAME and DOCKERHUB_TOKEN (or run docker login)"
    info "using existing Docker Hub login"
  fi
}
login_ghcr() {
  local user="${GHCR_USER:-}" token="${GHCR_TOKEN:-}"
  if [ -z "$token" ] && command -v gh >/dev/null && gh auth status >/dev/null 2>&1; then
    token="$(gh auth token)"; user="${user:-$(gh api user -q .login)}"
  fi
  if [ -n "$user" ] && [ -n "$token" ]; then
    echo "$token" | docker login ghcr.io -u "$user" --password-stdin >/dev/null
    info "logged in to ghcr.io as $user"
  else
    grep -q 'ghcr.io' "${DOCKER_CONFIG:-$HOME/.docker}/config.json" 2>/dev/null \
      || die "not logged in to ghcr.io: set GHCR_USER and GHCR_TOKEN (PAT with write:packages) or use gh auth login"
    info "using existing ghcr.io login"
  fi
}
for img in "${IMAGES[@]}"; do
  case "$img" in ghcr.io/*) login_ghcr ;; *) login_hub ;; esac
done

# ---- build and push ---------------------------------------------------------
if ! docker buildx inspect "$BUILDER" >/dev/null 2>&1; then
  info "creating buildx builder $BUILDER"
  docker buildx create --name "$BUILDER" --driver docker-container >/dev/null
fi
docker run --privileged --rm tonistiigi/binfmt --install all >/dev/null 2>&1 || \
  echo "warning: could not install QEMU emulators; cross-arch builds may fail" >&2

META="$(mktemp)"; trap 'rm -f "$META"' EXIT
info "building and pushing"
docker buildx build --builder "$BUILDER" \
  --platform "$PLATFORMS" \
  --build-arg "VERSION=$VERSION" --build-arg "COMMIT=$COMMIT" \
  --provenance=mode=max --sbom=true \
  --metadata-file "$META" \
  "${TAG_ARGS[@]}" --push .

DIGEST="$(sed -n 's/.*"containerimage.digest": *"\(sha256:[0-9a-f]*\)".*/\1/p' "$META" | head -1)"
[ -n "$DIGEST" ] || die "could not determine the pushed image digest"
info "pushed digest $DIGEST"

# ---- sign -------------------------------------------------------------------
if [ "$SIGN" = 1 ]; then
  if command -v cosign >/dev/null; then
    for img in "${IMAGES[@]}"; do
      info "signing $img@$DIGEST (keyless; a browser window may open for OIDC login)"
      cosign sign --yes "$img@$DIGEST"
    done
  else
    echo "warning: cosign not installed, images are NOT signed (https://docs.sigstore.dev/cosign/installation/)" >&2
  fi
fi

# ---- Docker Hub description ---------------------------------------------------
# Docker Hub does not take the README from the image; it is set through its API.
sync_hub_readme() {
  local repo="$DOCKERHUB_IMAGE" user="${DOCKERHUB_USERNAME:-}" token="${DOCKERHUB_TOKEN:-}"
  if [ -z "$user" ] || [ -z "$token" ]; then
    echo "warning: README not synced to Docker Hub (set DOCKERHUB_USERNAME and DOCKERHUB_TOKEN)" >&2
    return 0
  fi
  command -v curl >/dev/null && command -v python3 >/dev/null || { echo "warning: curl and python3 are needed to sync the Docker Hub README" >&2; return 0; }
  local jwt payload code
  jwt="$(curl -fsS -X POST https://hub.docker.com/v2/users/login \
        -H 'Content-Type: application/json' \
        -d "$(python3 -c 'import json,sys; print(json.dumps({"username": sys.argv[1], "password": sys.argv[2]}))' "$user" "$token")" \
        | python3 -c 'import json,sys; print(json.load(sys.stdin)["token"])')" \
    || { echo "warning: Docker Hub API login failed; README not synced" >&2; return 0; }
  payload="$(python3 -c 'import json; print(json.dumps({"full_description": open("README.md").read()}))')"
  code="$(curl -sS -o /tmp/hub-readme.out -w '%{http_code}' -X PATCH "https://hub.docker.com/v2/repositories/$repo/" \
        -H "Authorization: JWT $jwt" -H 'Content-Type: application/json' -d "$payload")"
  if [ "$code" = 200 ]; then
    info "Docker Hub README updated for $repo"
  else
    echo "warning: Docker Hub README update failed (HTTP $code): $(head -c 300 /tmp/hub-readme.out)" >&2
  fi
}
if [ "$README" = 1 ]; then
  for img in "${IMAGES[@]}"; do
    case "$img" in ghcr.io/*) ;; *) sync_hub_readme ;; esac
  done
fi

# ---- git tag ----------------------------------------------------------------
if [ "$GIT_TAG" = 1 ] && [ "$EDGE" = 0 ]; then
  if git rev-parse -q --verify "refs/tags/v$VERSION" >/dev/null; then
    info "git tag v$VERSION already exists"
  else
    git tag -a "v$VERSION" -m "Release v$VERSION"
  fi
  git push origin "v$VERSION"
fi

echo
info "published:"
for img in "${IMAGES[@]}"; do for t in "${TAGS[@]}"; do echo "   docker pull $img:$t"; done; done
echo "   digest: $DIGEST"
echo
echo "Next: create the GitHub release notes, and verify with:"
echo "   docker buildx imagetools inspect ${IMAGES[0]}:${TAGS[0]}"
