# Imported Node workflow reference

This directory contains the imported Lite-Plus-agent workflow definitions. ENB
runs the workflows in the repository root, under `.github/workflows/`. Use the
[ENB release guide](../../../releases/README.md) for current publishing.

The reference below describes the imported workflows for maintenance and upstream comparison.

## Workflow summary

| Workflow | Trigger | Output |
| --- | --- | --- |
| `build.yml` | Push to `main` | CI artifacts for the pushed commit |
| `snapshot.yml` | Manual dispatch | Snapshot prerelease and mutable `snapshot` image |
| `release.yml` | Published stable release | Platform binary assets |
| `release-docker.yml` | Published stable release or manual dispatch | Stable Docker tags and Head catalog sync |
| `generate-release-notes.yml` | Published stable release or manual dispatch | Release notes |
| `follow-lite-agent.yml` | Hourly or manual dispatch | Merge an upstream stable tag and publish a Plus-agent patch |

## Build conventions

Release and snapshot assets use `Lite-Plus-agent-${GOOS}-${GOARCH}`; Windows adds
`.exe`. The imported Dockerfile accepts prebuilt Linux binaries named
`Lite-Plus-agent-${TARGETOS}-${TARGETARCH}`.

Builds embed the version and update repository:

```sh
-ldflags="-s -w -X github.com/NodokaQwQ/EasyNetworkBuilder-Node/update.CurrentVersion=${VERSION} -X github.com/NodokaQwQ/EasyNetworkBuilder-Node/update.Repo=${GITHUB_REPOSITORY}"
```

Stable binary versions use the numeric release version. The commit identifier
remains in the OCI revision label and Head release catalog. Snapshot builds may
use their timestamp version. `update.CurrentVersion` supplies the update check
and reported version. `update.Repo` selects the release repository.

The imported workflows pin Go `1.27.3`, verify `go env GOVERSION` and set
`GOTOOLCHAIN=local`. The module requires Go `1.27` for Xray. Keep the toolchain
consistent across CI, snapshots and stable builds.

## CI artifacts

`build.yml` builds Windows, Linux, macOS and FreeBSD targets and uploads artifacts
for the pushed ref tip. The matrix excludes `windows/arm`, `darwin/386` and
`darwin/arm`. Separate pushes produce separate runs.

## Snapshot publishing

`snapshot.yml` runs by manual dispatch on `main`. It uses concurrency group
`snapshot-${{ github.ref }}` with cancellation, and checks that the selected commit
matches `origin/main` before building and before publishing release assets or images.

Snapshot tags use a UTC timestamp:

```text
Snapshot-yymmddhhMM
```

The timestamp is embedded in `update.CurrentVersion`. The binary job builds the
release platform matrix, creates a GitHub prerelease and uploads the matching
assets. After publishing, cleanup removes older `Snapshot-*` prereleases and tags.

The Docker job builds Linux amd64/arm64 and publishes the moving tag:

```text
ghcr.io/<owner>/<repo>:snapshot
```

Image update tools follow this tag's changing digest. A timestamp-pinned image
stays on its selected snapshot. If timestamp tags are added, keep `snapshot` as
the moving reference.

## Stable releases

`release.yml` builds platform binaries and attaches them to the published release.
Its stable-release guard is:

```yaml
if: ${{ !github.event.release.prerelease }}
```

`release-docker.yml` builds a Linux/amd64 image and publishes the immutable
release tag on stable release events. It also accepts manual dispatch and never
moves the `latest` tag:

```yaml
if: ${{ github.event_name == 'workflow_dispatch' || !github.event.release.prerelease }}
```

The Docker workflow publishes `docker.io/nodokaqwq/enb-node` and then commits the
immutable digest to the Head repository's `releases/node-stable.json`. Stable
release notes must contain:

```text
from_versions: 0.4.2,0.4.2+86e8a989d57bd1c80b57498e7b51e28cc71086a7,0.4.3,0.4.3+068bf45dae8d88a7370c0374a56523fe76f8f44e,0.4.4,0.4.4+23ff546b4fff82dcafc446e00a70b2680df4020f
min_head: 0.4.3
```

Configure `DOCKERHUB_USERNAME`, `DOCKERHUB_TOKEN`, and
`ENB_HEAD_REPO_TOKEN` secrets. The last token needs contents write access to
`NodokaQwQ/EasyNetworkBuilder`; without it the image release succeeds but the
catalog synchronization fails visibly.

`generate-release-notes.yml` uses the same event guard and can generate notes for
a selected tag. Snapshot prereleases keep their generated snapshot notes.

## Binary and container updates

Stable binary updates use `update.CheckAndUpdate()` and the self-update library's
stable-release selection. Snapshot binaries select the newest non-draft
`Snapshot-*` prerelease containing the exact platform asset.

Container image updates replace the image and recreate the container. Binary
self-update changes only the running container's writable layer; recreating it
restores the image's program. Successful binary replacement exits with status
`42`, so the process requires a supervisor to restart.

The compatibility markers `/.lite-plus-agent-container`, `/.lite-agent-container`
and `/.komari-agent-container` identify containers for snapshot-aware update
handling. Snapshot containers leave updates to image tooling. ENB managed Node
deployments use the ENB stable catalog and dedicated Node upgrade flow.

## Following upstream Lite-agent

`follow-lite-agent.yml` accepts stable four-part tags by hourly schedule or manual
dispatch with optional `lite_agent_tag`. Drafts, prereleases and snapshots are
excluded. A tag already recorded in `plus-baseline.json` ends the run.

The workflow merges the tag, keeps Plus version and branding fields, and retains
upstream functional changes. Other conflicts open a `follow/lite-agent-<tag>` PR
for review. After a successful merge it preserves Xray/sing-box requirements,
updates the version fields, runs the terminal/update/cmd tests with
`with_quic,with_utls`, then tags and publishes a Plus-agent release.

The workflow uploads binaries itself. `PLUS_FOLLOW_TOKEN` with the required
contents and workflow permissions also allows dispatching Docker publishing.

`plus-baseline.json` tracks two fields:

- `lite_plus_agent`: the Plus-agent version.
- `lite_agent`: the upstream tag already merged.

For a Plus-only change, update `lite_plus_agent`; for an upstream merge, update
`lite_agent` and increment the fourth Plus-agent version segment.

## Maintenance checklist

- Match binary names to the installer, updater and Dockerfile.
- Embed `update.CurrentVersion` and the intended repository in release binaries.
- Keep stable workflows restricted to stable events and snapshots to prereleases.
- Keep the moving `snapshot` image tag separate from stable `latest`.
- Publish only the current `main` snapshot and clean older snapshots afterward.
- Retain the two-field baseline format and review merge conflicts before release.
