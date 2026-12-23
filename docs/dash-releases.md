# Dash's releases

This page is about releasing Dash itself. To build, tag and deploy your own projects, see
[Releases](releases.md).

Every `X.Y.Z` tag (e.g. `1.2.0`, no `v`) pushed to GitHub builds Dash for Linux, macOS and Windows (amd64 and arm64) and attaches
the archives to a [GitHub release](https://github.com/klahr/dash/releases), together with a
`checksums.txt`: a `.tar.gz` for Linux and macOS, a `.zip` for Windows (whose binaries end in
`.exe`; Windows is for [runners](several-computers.md#windows-runners), not hubs). Each archive holds `dash` and `dash-mcp`, plus the license, the
README, `.env.example` and `deploy/dash.service`. The builds are static (CGO off), so they run on
a machine without Go.

The same tag publishes the hub's container image to `ghcr.io/<owner>/dash` (`<owner>` being the
GitHub account or organization the repository belongs to), for linux/amd64 and linux/arm64,
tagged with the version (`1.2.0`) and `latest` (not for pre-releases). It is built
from the release binary with [`deploy/Dockerfile.release`](../deploy/Dockerfile.release), so it
reports the same `dash version`; see [Run the hub with Docker](deploy.md#run-the-hub-with-docker).
The archives also carry the compose setup (`deploy/docker-compose*.yml`,
`deploy/docker.env.example`, `deploy/caddy/`).

## Install a release

This takes the latest release and checks it. Set `OS` and `ARCH` for your computer, and
`VERSION` to pin another release:

```sh
OS=linux ARCH=amd64   # OS: linux or darwin, ARCH: amd64 or arm64
VERSION=$(curl -fsSL -o /dev/null -w '%{url_effective}' https://github.com/klahr/dash/releases/latest)
VERSION=${VERSION##*/}
curl -fLO "https://github.com/klahr/dash/releases/download/$VERSION/dash_${VERSION}_${OS}_${ARCH}.tar.gz"
curl -fLO "https://github.com/klahr/dash/releases/download/$VERSION/checksums.txt"
sha256sum --ignore-missing -c checksums.txt   # macOS: shasum -a 256 --ignore-missing -c checksums.txt
mkdir dash && tar -xzf "dash_${VERSION}_${OS}_${ARCH}.tar.gz" -C dash
cd dash && mkdir bin && mv dash dash-mcp bin/
cp .env.example .env
```

Then go on with the [Quick start](../README.md#quick-start) from editing `.env`.

## Cut a release

From an up-to-date `main` whose CI is green:

```sh
git tag -a 1.2.0 -m "1.2.0"
git push origin 1.2.0
```

Or from the dashboard: open the Dash project on **Releases** and press **Ship**, which tags the next
patch, waits for the workflow below and deploys ([Ship](releases.md#ship)). For another version, or
to tag without deploying, use **Edit version and notes** under it. The workflow runs for tags matching
`[0-9]+.[0-9]+.[0-9]+*`, which is the project's default tag format `X.Y.Z`.

Tag a commit on `main` after its CI there is green. The
[Release workflow](../.github/workflows/release.yml) doesn't run the tests again. It checks that
the push run of the CI workflow (`ci.yml`) on `main` passed on the tagged commit, and waits up
to about 20 minutes if it is still running. A pull request's run on the same commit doesn't
count. It also runs `govulncheck` again. Then GoReleaser
([`.goreleaser.yaml`](../.goreleaser.yaml)) builds and publishes the release, with a changelog
from the commits since the previous tag. A tag with a suffix, such as `1.2.0-rc.1`, is marked
as a pre-release.

If the check fails (the CI run failed or was cancelled, or the commit isn't on `main`), re-run CI on
that commit in GitHub Actions. When it is green, re-run the Release workflow.

The workflows pin an exact GoReleaser version (`version:` in
[`release.yml`](../.github/workflows/release.yml) and [`ci.yml`](../.github/workflows/ci.yml)).
Dependabot doesn't update it: bump it by hand, to the same value in both files.

To try the build locally without publishing anything (output in `dist/`; the images need
`docker buildx`):

```sh
goreleaser check
goreleaser release --snapshot --clean
```

## Versions

The version is stamped into the binaries at link time:

```sh
dash version        # or dash -version; dash-mcp -version
```

A release prints its tag, e.g. `dash 1.2.0`; a build from source without the linker flag prints
`dash dev`. Dash also logs the version at startup and returns it as `release` from
`/api/version`.

## Release notes

Changes that need something from you, or that you will notice, when you upgrade. The full list
of changes is in each GitHub release's changelog.

### Next release

- **Ship a release in one click.** **Ship 1.4.1 to production** on a project's **Releases** pane tags
  the changes that are ready, waits for the release build and deploys. Approvals and freezes still
  hold. A release deploy you start now also goes when no workflow runs on its tag, instead of
  failing. In the API, `ship_to` on `POST /api/projects/{id}/tags` does the same. See
  [Ship](releases.md#ship).
- **Releases says what to do next.** Each project has one sentence and one button, those that need
  you first. Its pane shows what is live, the changes waiting and the next step; deploys, builds,
  environments and tagging are in folded sections below. See
  [The Releases page](releases.md#the-releases-page).
- **Releases replaces the Builds sheet, History → Deploys and the docs' Deploys page.** Builds,
  tagging and environments are now in each project's pane on **Releases**. Old Deploys
  addresses open it. See [Releases](releases.md).
- **Environments have one Source.** The old trigger, release-tag, wait-for-build and live-first
  settings are now **Source** (Main, Releases or Promote from) and **Deploys on its own**. The
  **Build command** is part of the deploy script. Dash converts your environments, and an
  environment whose old settings kept it from ever deploying on its own still deploys nothing on
  its own until you turn it on. See [Upgrading](releases.md#upgrading).

### 0.9.0

- **Runner clones move to `<projects>/<org>/<owner>/`.** A runner's clones of the hub's projects
  now go in a folder for the remote's owner (the GitHub user or organization) inside the
  organization's folder, `<-projects>/<org folder>/<owner>/<repo>`. Clones the runner made
  itself move there on their own, the same way as the move into the organization's folder in
  0.4.0.

### 0.4.0

- **Runner clones move to `<projects>/<org>/`.** A runner now keeps its clones of the hub's
  projects in its organization's folder, `<-projects>/<org folder>/<repo>`, instead of straight in
  `<-projects>/`. Clones the runner made itself move there on their own, on the runner's first
  start after the upgrade or at the hub's next link of the project, worktrees and task branches
  and all (the log says `runner: moved <old> → <new>`). A project with tasks running or merging,
  or a preview or try session open, at that time moves later, once it is idle. Checkouts the
  runner adopted, and old clones under `<-projects>/hub/`, stay where they are. See
  [Where a runner keeps a shared project](several-computers.md#where-a-runner-keeps-a-shared-project).
