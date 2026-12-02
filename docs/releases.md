# Releases

## The Releases page

**Releases** shows every project's builds, releases and deploys on one page, a row per project.

### Open it

- Click **Releases** in the sidebar, under **Organization**. On a phone it is in the menu.
- Or press <kbd>g</kbd> <kbd>r</kbd>.
- Or click the build count in the top bar, such as **1 failing**. It shows while a project's build
  on the default branch fails or runs.
- Or open `/releases`, for example `https://dash.example.com/releases`. One project's row is at
  `/p/<project>/releases`.

### What a row shows

- **Project**, with a stripe in the project's color, as on **All projects**.
- **Build**: how the latest build of the default branch went, such as **Passed · 4m ago**,
  **Failed · test** or **Running · ~2m**. Click it to open the run on GitHub.
- **Unreleased**: the commits on the default branch since the last release tag, such as
  **3 commits**.
- A column for each environment, in promote order (**staging** before **production**). Each
  shows the version live there in bold and, under it, its state: **live 2h**, **up to date**,
  **1 behind staging**, **Awaiting approval**, **Deploying 1.4.1** or **Deploy failed**.

A project with builds but no environments shows only its build, and its environment cells
stay empty. A project with neither isn't listed: give it a GitHub repository, or environments in
**Project settings → Deploy**.

The rows update on their own as builds and deploys move on.

### Act on a row

Each row has one button for the next step:

| Button                   | When                                          | Does |
|--------------------------|-----------------------------------------------|------|
| **Ask Claude to fix it** | the build failed                              | queues a task for Claude to find out why and fix it |
| **Approve x.y.z**        | a deploy waits for your approval              | approves it, as an environment's **Approve** does |
| **Promote x.y.z**        | an environment is behind the one before it    | deploys what is live there, as an environment's **Promote** does |
| **New release**          | the build passed and there are unreleased commits | opens the project's pipeline at **Release** |

The **…** beside it has the rest: **Retry failed jobs** or **Re-run build**, the build on
GitHub, other approvals and promotions, **New release…**, and **Deploy…**, which opens the
project's pipeline at **Environments**.

## The pipeline

Click a row to open the project's pipeline in a pane beside the list (full screen on a phone,
with **Back**). Close it with the X, or <kbd>Esc</kbd>. On the page, <kbd>j</kbd> and <kbd>k</kbd>
move between the rows and <kbd>Enter</kbd> opens one.

You also get there from:

- <kbd>g</kbd> <kbd>d</kbd>, or `:ci`, for the open project.
- **Builds…** in the **▾** menu beside **Run**, and the ring on the project in the sidebar while a
  build runs.
- **Releases →** in **History**.
- A deploy waiting for approval on **Needs you**: **Open on Releases**.

Its address is `/p/<project>/releases/pipeline`, or `/releases/<project>` from every project's
page.

### The strip

The top of the pane shows the steps from commit to production, for example:

`main (3 new) → 1.4.0 built → staging live → production 1 behind`

- `main (3 new)`: the default branch, and its commits since the last release tag. Its dot is the
  build's color.
- `1.4.0 built`: the last release tag, and how its release build went (**building**, **built** or
  **build failed**).
- One step per environment, in promote order: **live**, **1 behind**, **awaiting approval**,
  **deploying** or **failed**.

Click a step to go to its section.

### Build

The default branch's builds on GitHub Actions, newest first:

- A running build shows a bar and how long it has left, from how long its workflow usually takes.
- **Ask Claude to fix it** queues a task to find out why the build failed and fix it.
- **Retry failed jobs** runs the failed jobs again on GitHub; **Re-run build** runs a build that
  passed again.
- **Check now** reads the builds from GitHub now.
- **Deploy…** on the newest commit that passed, and on a release whose build passed. See
  [Deploy from a build](deploys.md#deploy-from-a-build).

This section shows for a project with a GitHub repository. See [GitHub](github.md#builds).

### Release

Tag the tip of the default branch: pick **Patch**, **Minor** or **Major** (or type another
version), edit the notes, and press **Tag … and push**. Warnings say when to wait, such as a
failed build or tasks still running. The section lists the environments that deploy the tag on
their own, and the button names them. This is the main place to tag a release. See
[Tag a release](github.md#tag-a-release).

To tag an older commit, open it in **History** and choose **Tag release…**.

### Environments

A card per environment: what is live there, **Deploy…**, **Promote**, **Roll back** and
**Approve**. Below them are the deploys, newest first. Click one to open it, with its log, in a
pane over the pipeline. Close it to go back to the pipeline. See [Deploys](deploys.md#deploy).

**Settings…** opens **Project settings → Deploy**.

### Show and hide projects

**Projects** above the list is the same filter as on **All projects**, and hides the same
projects. See [Show and hide projects](all-projects.md#show-and-hide-projects). On
`/p/<project>/releases`, **All projects** shows every project again.

## Dash's own releases

The rest of this page is about releasing Dash itself.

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

### Install a release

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

### Cut a release

From an up-to-date `main` whose CI is green:

```sh
git tag -a 1.2.0 -m "1.2.0"
git push origin 1.2.0
```

Or from the dashboard: in the Dash project's **History**, click the commit and choose **Tag
release…** ([Tag a release](github.md#tag-a-release)). The workflow runs for tags matching
`[0-9]+.[0-9]+.[0-9]+*`, which is the project's default tag format `X.Y.Z`.

The [Release workflow](../.github/workflows/release.yml) runs the tests, then GoReleaser
([`.goreleaser.yaml`](../.goreleaser.yaml)) builds and publishes the release, with a changelog
from the commits since the previous tag. A tag with a suffix, such as `1.2.0-rc.1`, is marked
as a pre-release.

The workflows pin an exact GoReleaser version (`version:` in
[`release.yml`](../.github/workflows/release.yml) and [`ci.yml`](../.github/workflows/ci.yml)).
Dependabot doesn't update it: bump it by hand, to the same value in both files.

To try the build locally without publishing anything (output in `dist/`; the images need
`docker buildx`):

```sh
goreleaser check
goreleaser release --snapshot --clean
```

### Versions

The version is stamped into the binaries at link time:

```sh
dash version        # or dash -version; dash-mcp -version
```

A release prints its tag, e.g. `dash 1.2.0`; a build from source without the linker flag prints
`dash dev`. Dash also logs the version at startup and returns it as `release` from
`/api/version`.

### Release notes

Changes that need something from you, or that you will notice, when you upgrade. The full list
of changes is in each GitHub release's changelog.

#### Next release

Nothing yet.

#### 0.9.0

- **Runner clones move to `<projects>/<org>/<owner>/`.** A runner's clones of the hub's projects
  now go in a folder for the remote's owner (the GitHub user or organization) inside the
  organization's folder, `<-projects>/<org folder>/<owner>/<repo>`. Clones the runner made
  itself move there on their own, the same way as the move into the organization's folder in
  0.4.0.

#### 0.4.0

- **Runner clones move to `<projects>/<org>/`.** A runner now keeps its clones of the hub's
  projects in its organization's folder, `<-projects>/<org folder>/<repo>`, instead of straight in
  `<-projects>/`. Clones the runner made itself move there on their own, on the runner's first
  start after the upgrade or at the hub's next link of the project, worktrees and task branches
  and all (the log says `runner: moved <old> → <new>`). A project with tasks running or merging,
  or a preview or try session open, at that time moves later, once it is idle. Checkouts the
  runner adopted, and old clones under `<-projects>/hub/`, stay where they are. See
  [Where a runner keeps a shared project](several-computers.md#where-a-runner-keeps-a-shared-project).
