# Releasing

Images are published as **`xerobi/time`** (Docker Hub) and **`ghcr.io/xerobi/time`** (GitHub Container Registry), always together, always from the same build.

## Versioning

[Semantic versioning](https://semver.org). A release `1.4.2` publishes the tags `1.4.2`, `1.4`, `1` and `latest`. Versions below `1.0.0` skip the bare major tag, and prereleases such as `1.5.0-rc.1` get only their exact tag. `edge` tracks `main` and is rebuilt weekly. Release tags are immutable by convention: never re-push one.

| Change | Bump |
|---|---|
| Breaking: renamed/removed `TIME_*` variable, changed default behaviour, dropped capability or architecture | major |
| New variable or feature, backwards compatible | minor |
| Fixes, docs, base-image/chrony updates | patch |

## Finding the next version (no more looking at GitHub)

The version always comes from the latest git tag. Never type it by hand:

```bash
make version
# latest release : v1.4.2
# commits since  : 7
# next patch     : 1.4.3   (fixes, docs, dependency updates)
# next minor     : 1.5.0   (new features, backwards compatible)
# next major     : 2.0.0   (breaking changes)
```

(`scripts/version.sh` fetches tags from `origin` first, so it is correct even if you have not pulled.) Prerelease tags such as `v1.5.0-rc.1` are ignored when computing the next version. Before the first release, `next minor` gives `0.1.0`.

## Release in one command

```bash
make release BUMP=patch            # dry run: shows the version and the commits that go into it
make release BUMP=patch PUSH=1     # do it
```

`scripts/release.sh` refuses unless you are on `main`, the tree is clean, `main` matches `origin/main`, and there are commits since the last tag. It then moves the *Unreleased* section of `CHANGELOG.md` under the new version and date, commits `release vX.Y.Z`, tags, and pushes both, which starts the **Publish image** workflow. If `main` is protected and rejects direct pushes, add `--tag-only` (`scripts/release.sh patch --push --tag-only`): it tags the current commit without a changelog commit.

## Release from the GitHub website

*Actions → Release → Run workflow*, choose `patch`, `minor` or `major`. It works out the next version from the latest tag, tags the branch (default `main`), and starts **Publish image** for it. Use this when you are not at your computer.

## Standard release (GitHub Actions) - recommended

1. Make sure `main` is green and `CHANGELOG.md` has the changes under a new `## X.Y.Z - YYYY-MM-DD` heading (move them from *Unreleased*).
2. Run `make release BUMP=patch PUSH=1` (or use the *Release* workflow on GitHub). This is the same as tagging and pushing by hand:
   ```bash
   git tag -a v1.4.2 -m "v1.4.2"
   git push origin main v1.4.2
   ```
3. The **Publish image** workflow then, in order: builds an amd64 candidate and **scans it with Trivy (CRITICAL/HIGH, fixable)**; if clean, builds `amd64`, `arm64`, `arm/v7`, pushes to both registries with SBOM and provenance, **signs both with cosign (keyless)**, syncs the Docker Hub description from `README.md`, and creates the GitHub release with generated notes.
4. Check the run, then [verify the result](#verifying-a-release).

If the scan fails, nothing is pushed. Fix or wait for the upstream Debian/chrony patch, then re-run the workflow (*Actions → Publish image → Run workflow*) on the same ref.

## Manual release (your machine)

Use this if Actions is unavailable or you need an out-of-band hotfix. Setup is in [setup.md](setup.md#3-local-tools-only-for-manual-releases).

```bash
scripts/publish.sh --bump patch                 # dry run: version taken from the latest tag; pushes nothing
scripts/publish.sh --version 1.4.2              # same, with an explicit version
scripts/publish.sh --bump patch --push --git-tag
```

What `--push` does: runs `go vet`/`go test -race`, refuses a dirty tree, logs in to both registries (from `DOCKERHUB_*` / `GHCR_*` or `gh auth`), builds all three architectures with SBOM and provenance in one `buildx` run, pushes every tag to both registries, signs the digest with cosign if installed, and (with `--git-tag`) creates and pushes `v1.4.2`.

Useful flags: `--registry dockerhub|ghcr` (retry one registry), `--platforms linux/amd64` (fast test push), `--no-latest` (patch an old line), `--edge` (publish the `edge` tag), `--no-sign`.

> Do not publish the same version from both the workflow and the script. If you used the script, **do not push the tag afterwards** (that would trigger the workflow and overwrite the tags). Use `--git-tag` only when you intend the script to be the release, and push the tag last.

Then create the GitHub release by hand: `gh release create v1.4.2 --generate-notes`.

## Verifying a release

```bash
# tags and platforms exist on both registries
docker buildx imagetools inspect xerobi/time:1.4.2
docker buildx imagetools inspect ghcr.io/xerobi/time:1.4.2

# the two registries serve the identical image
diff <(docker buildx imagetools inspect xerobi/time:1.4.2 --format '{{.Manifest.Digest}}') \
     <(docker buildx imagetools inspect ghcr.io/xerobi/time:1.4.2 --format '{{.Manifest.Digest}}') && echo identical

# signature (keyless, issued to the GitHub workflow)
cosign verify xerobi/time:1.4.2 \
  --certificate-identity-regexp 'https://github.com/xerobi/time/.*' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com

# it starts, and reports the right version
docker run --rm xerobi/time:1.4.2 version
```

(An image signed from your own machine verifies with your own OIDC identity instead of the workflow regexp.)

## After releasing

- Upgrade one production node first, watch `xerobi_time_synchronised` and the health check for a while, then roll through the rest. In a cluster upgrade followers first and the leader last.
- NTS keys and drift live in the `/var/lib/chrony` volume, so clients' cookies survive upgrades.

## Hotfixes, rollbacks, yanking

- **Rollback:** deploy the previous version tag (or digest). Config is compatible within a major version.
- **Hotfix an old line:** branch from the old tag, fix, release `X.Y.(Z+1)` with `--no-latest` (script) so `latest` stays on the newest line.
- **Bad release:** never delete or overwrite tags people may have pulled. Publish a fixed patch release, mark the GitHub release as pre-release/deprecated with a note, and move `latest` forward (publishing the fix does it automatically).
- **Security fix in Debian/chrony:** the weekly `edge` rebuild picks it up; cut a patch release to ship it under a version tag.

## Release checklist

- [ ] CI green on `main`; `make smoke` passes locally if the Dockerfile changed
- [ ] `CHANGELOG.md` updated; README configuration table matches any new/changed `TIME_*` variable
- [ ] Tag `vX.Y.Z` pushed (or script run) - not both
- [ ] Workflow green: scan, push, sign, release
- [ ] `imagetools inspect` shows all three platforms on both registries; digests identical
- [ ] `cosign verify` passes; `docker run xerobi/time:X.Y.Z version` is right
- [ ] GHCR package is public and linked to the repo (first release only)
- [ ] One node upgraded and healthy before rolling the rest
