# Releases

**Releases** is where a project goes from a commit to production. There is one path:

`commit → release → environments in a row`

1. Work lands on the default branch. Its CI is the [build](#build).
2. You [ship](#ship) it: one click tags a release, waits for its build and deploys it to the first
   environment.
3. You promote it from there, environment by environment. Each [environment](#environments) deploys
   from its **Source**: the default branch, the release tags, or what is live on the environment
   before it. To deploy anything by hand, use the environment's **Deploy…**.

Your own scripts do the deploying. Dash runs them on a runner, tells them what they deploy, and
keeps a record of each deploy, so you can see what is live where.

To connect a project to GitHub and set up its CI, see [GitHub](github.md#builds). To release Dash
itself, see [Dash's releases](dash-releases.md). If you set up environments before this page was
rewritten, see [Upgrading](#upgrading).

## The Releases page

The page says what each project needs now. Open it with **Releases** in the sidebar (on a phone,
in the menu), <kbd>g</kbd> <kbd>r</kbd>, the build count in the top bar (such as **1 failing**),
or `/releases`. One project's row is at `/p/<project>/releases`.

A row has the project, one sentence and at most one button. The rows are in three groups:

- **Needs you**: there is a next step, or something failed.
- **In progress**: something is building, deploying or waiting, and needs nothing from you.
- **Up to date**: nothing to do. The sentence says what is live, such as **1.4.1 live**.

The sentence is the most important thing, and the button is the next step:

| Sentence                                          | Button                   | Does |
|---------------------------------------------------|--------------------------|------|
| **Build failed: test**                            | **Ask Claude to fix it** | queues a task to find out why and fix it |
| **1.4.1 is waiting for your approval**            | **Approve 1.4.1**        | approves the deploy |
| **Deploy to production failed**                   | the next step below, else **See what failed** | opens the deploy, with its log |
| **Release build of 1.4.1 failed**                 | the next step below, else **Ask Claude to fix it** | queues a task to fix it |
| **1.4.1 is not on production yet**                | **Deploy 1.4.1 to production** | opens **Deploy…** with the release chosen |
| **1.4.1 is on staging, not on production yet**    | **Promote to production** | opens **Deploy…** with the promotion chosen |
| **4 changes ready to ship**                       | **Ship…**                | opens the pane at the button that [ships](#ship) them |
| **4 changes ready to ship**, with nowhere to ship to | **Release…**          | opens the pane at the button that [tags](#tag-a-release) them |

When several are true, the first in this table wins. **Deploy 1.4.1 to …** suggests the latest release for
an environment that takes **Main** or **Releases** and doesn't deploy on its own. It never suggests
going backwards: when what is live there already has the release, there is nothing to deploy. It
suggests a pre-release only where **Include pre-releases** is on.

A *change* is a commit on the default branch since the last release tag. Changes are ready to ship
once their build passes.

The **…** beside the button has the rest, such as **Re-run build** and **Deploy…**. **Projects**
above the list hides projects, as on [All projects](all-projects.md#show-and-hide-projects). A
project with neither a GitHub repository nor environments isn't listed.

## A project's pane

Click a row to open the project in a pane beside the list (full screen on a phone, with **Back**).
Close it with the X, or <kbd>Esc</kbd>. Its address is `/p/<project>/releases/pipeline`. From top
to bottom it shows:

1. **Live**: each environment in promote order, with the version live there and since when.
2. **The changes waiting**: how many, and the first few. Click **3 more** to see the rest.
3. **Next step**: the row's button. **Ship** says here exactly what it does.
4. Four folded sections: [Deploys and rollback](#deploy), [Builds](#build),
   [Environment details](#environments) and [New release](#tag-a-release).

Click a section to open it. One opens by itself when something in it failed or needs you, and when
a button or link leads to it. Once you open or close a section, it stays that way until you close
the pane.

These go straight to a section:

- **Deploys and rollback**: <kbd>g</kbd> <kbd>d</kbd>, **Releases →** in **History**, and **Open
  on Releases** on a deploy in **Needs you**.
- **Builds**: `:ci`, and **Builds…** in the **▾** menu beside **Run**.
- **New release**: **Tag release…** on a commit in **History**.

## Build

"Build" means two things only: CI on the default branch, and the release build a release tag
starts. Everything an environment does to ship (compiling, packaging, uploading) is its
[deploy script](#the-deploy-script).

The **Builds** section shows the default branch's GitHub Actions runs, newest first, with a bar and
the time left on a running one. **Ask Claude to fix it** queues a task for a failed build, **Retry
failed jobs** and **Re-run build** run it again on GitHub, and **Check now** reads the builds now.
To set up the workflows, see [Builds](github.md#builds).

### When a build fails

Dash queues a task asking Claude to fix it, unless **Project settings →
Approval & push → Fix failed builds automatically** is off.

### Release builds

Dash also follows the runs a release tag starts, whether Dash pushed the tag or you did. A run for
a tag in the project's [tag format](#tag-format) is a release build, shown in **Builds** as building,
published or failed, and saved across restarts. Dash checks it every 15 seconds, or every 3
minutes with a working [GitHub webhook](github-webhooks.md).

## Ship

When the changes on the default branch have built, the next step is **Ship**. In the list, **Ship…**
opens the project's pane. There, the button says what one click does, such as **Ship 1.4.1 to
production**:

1. It tags the commit that built. The version is the next patch, and the notes are the Dash tasks
   merged since the last release.
2. It waits for the [release build](#release-builds).
3. It deploys that commit to the environment on the button.

To change the version, make a pre-release or edit the notes, click **Edit version and notes** under
the button. It opens [New release](#tag-a-release).

**Where it ships.** To the first environment with source **Main** or **Releases**. An environment
that deploys each merge on its own is passed over: it has the changes already. Environments that
deploy each release on their own deploy this one too, and the button names them: **Ship 1.4.1 to
staging and beta**. With `staging` → `production`, it ships to `staging`, and the next step is
**Promote to production**. With no environment to ship to, the button is **Release 1.4.1** and only
tags.

**Approvals.** Ship doesn't skip them. When the environment needs one, the pane says who can give it,
under the button. The deploy then waits for it.

**When you can't.** The button is disabled, and the pane says why: your role, a freeze or a
requirement. Dash checks these again when you click, and also that the version and the commit still
hold. If something is wrong, it says so and tags nothing. Two clicks, or two people, make one release.

After the click, the row and the pane say how far it is: **Building 1.4.1**, **Waiting for
approval**, **Deploying 1.4.1 to production**, then **1.4.1 live**. You can close the page. When the
build or the deploy fails, they say which, with one button for what to do.

A pushed tag is never deleted. If the release is tagged but can't deploy, Dash says why, and the next
step is **Deploy 1.4.1 to production**.

When no workflow runs on the tag, there is no build to wait for. Dash deploys as soon as that is
clear: about 3 minutes after the tag, or at once for a project not on GitHub.

## Tag a release

A release is a git tag in the project's [tag format](#tag-format), such as `1.4.0`. Only the
organization's owners and admins can tag.

**New release** in the project's pane is the whole form for a release. It takes the tip of the default
branch, as origin has it, or a commit you chose:

1. Pick **Patch**, **Minor** or **Major**, or type another version. Tick **Pre-release** for a
   release candidate.
2. Edit the notes. They start out as the Dash tasks merged since the previous release, and become
   the tag's message.
3. Read the warnings, such as a commit whose build isn't green.
4. Press **Ship 1.4.1 to staging** to tag and deploy it, as [Ship](#ship) does. Or press **Tag only**.

If the default branch changes after you pick a version or edit the notes, the form keeps your choices
and its commit, and says so. Click **Start again on the new tip** to tag the newer commit.

**Tag only** pushes the tag, and you deploy it from an environment's **Deploy…**. The environments
that deploy each release on their own still do; the form names them. When there is nowhere to ship
to, or a release has the commit already, the only button is **Release 1.4.1**, and it only tags. Dash
makes an annotated tag, pushes it, then follows its [release build](#release-builds).

To tag an older commit, open **History → Commits**, click the commit and choose **Tag release…**.
It opens **New release** with that commit chosen.

On a hub, a runner makes and pushes the tag. For a project on another computer, it is made there.

### Tag format

**Project settings → Deploy → Release tags → Tag format** names the tags. `X`, `Y` and `Z` stand for
the major, minor and patch version, each once and in that order, and anything else stays as it is:
`X.Y.Z` (the default), `vX.Y.Z`, `release-X.Y.Z`. Tags in another format are ignored. If a GitHub
Actions workflow runs on pushed tags and the format wouldn't match it, the settings say so.

### Pre-releases

A pre-release is a release candidate, such as `1.4.1-rc.1`. Dash orders tags as semver does:
`1.4.1-rc.1` < `1.4.1-rc.10` < `1.4.1`. Tick **Pre-release** to tag one. After a pre-release, the
choices start with **Next pre-release** and **Final release**, and the final one is picked. An environment takes pre-releases
only with **Include pre-releases**.

## Environments

An environment is a place the project is deployed to, such as `staging` or `production`. Add them
in **Project settings → Deploy**. Each has:

- **Name**: a lowercase word (`a-z`, `0-9`, `-`, `_`), up to 32 characters.
- **Deploy script**: the bash script that does the whole build and deploy. See
  [The deploy script](#the-deploy-script).
- **URL** (optional): where it is reached. Its health is checked once the script is done.
- **Runs on** (on a hub): the runner labels its deploys run on. Empty runs on any runner of the
  project. See [Where deploys run](several-computers.md#where-deploys-run).
- **Checks** (optional): what decides that a deploy is live. See [Checks](#checks).
- **Who and when**: **Source**, **Deploys on its own**, who may deploy and approve, and freezes.

Nothing goes in the repository: Dash keeps the environments.

### Source

**Source** says what an environment may deploy:

- **Main**: commits on the default branch. **Tests must pass on the commit** shows only here.
- **Releases**: release tags only. Tick **Include pre-releases** to take tags such as `1.4.1-rc.1`
  too. Anything else is refused, a rollback to an untagged commit too.
- **Promote from ▾ env**: only what is live on the environment you pick. This makes the promote
  chain. A chain in a circle, or naming a missing environment, isn't saved.

**Deploys on its own** says whether each new candidate deploys without anyone pressing
**Deploy…**. It is off by default:

- **Main**: each merged task deploys its commit. While one such deploy still waits to start, the
  next merge moves it on to the newer commit.
- **Releases**: each tag it takes deploys once its release build passes.
- **Promote from**: each deploy that goes live there is promoted.

A deploy it starts goes through the same queue, requirements, approvals and freezes as yours. One
a freeze blocks is recorded as **Failed**, with why. On a hub, the hub starts it.

A typical setup: `staging` with source **Releases** and **Deploys on its own**, and `production`
with source **Promote from ▾ staging**. Tag once, and `staging` deploys it. Press **Deploy…** on
`production` when you're ready.

### The deploy script

The script runs the whole build and the deploy, in a checkout of the commit that Dash keeps for
the environment on the runner. Files git ignores stay between deploys.

It gets these environment variables:

| Variable           | Value                                                        |
|--------------------|--------------------------------------------------------------|
| `DASH_ENV`         | the environment's name                                       |
| `DASH_COMMIT`      | the commit deployed                                          |
| `DASH_PREV_COMMIT` | the commit live before (empty for the first deploy)          |
| `DASH_ARTIFACT`    | what was built, on a promotion or a rollback                 |
| `DASH_DEPLOY_ID`   | the deploy's id                                              |
| `DASH_ROLLBACK`    | `1` on a rollback; unset otherwise                           |
| `DASH_URL`         | the environment's URL (in the verify command: the deploy's)  |
| `DASH_OUTPUT`      | a file the script may write results to                       |

When `DASH_ARTIFACT` is set, skip the build: the script deploys what was already built. A script
may write `key=value` lines to `$DASH_OUTPUT`:

```sh
echo "url=https://staging.example.com" >> "$DASH_OUTPUT"
echo "artifact=web-1.4.2.tar.gz" >> "$DASH_OUTPUT"
```

`url` replaces the environment's URL for this deploy (and is the one checked). `artifact` is what a
promotion or rollback hands on. A script that ignores all of this still works.

### Secrets

Secrets stay on the runners. An environment that needs them gets a file on each runner that
deploys it, named after the environment. With none, deploys run with no extra secrets.

```sh
mkdir -p ~/.dash/env
chmod 700 ~/.dash/env
cat > ~/.dash/env/production.env <<'EOF'
API_TOKEN=…
DATABASE_URL=postgres://…
EOF
chmod 600 ~/.dash/env/production.env
```

One `KEY=VALUE` per line (`#` comments and blank lines are skipped). The script gets them as
environment variables, and the runner masks their values in the log. The hub never sees them.

## Deploy

**Deploys and rollback** in the project's pane has a card for each environment, and the deploys
below. A card has **Deploy…**, **Roll back** and **Approve**, when they apply, and shows a deploy
that is running, queued or waiting. When **Deploy…** is greyed out, the card says why: your role,
or a freeze.

**Environment details** has the rest of each environment: its URL; what is live there, since when,
and its version (`1.4.0 (a1b2c3d4)`); its source and whether it deploys on its own; how far it is
ahead of the others; and on a hub, its runners. **Settings…** opens **Project settings → Deploy**.

### Deploy…

**Deploy…** on a card is the one place to deploy and to promote. Its picker lists only what the
environment's [source](#source) allows, newest first: commits on the default branch, release tags,
or **Promote 1.4.1 from staging**. Each shows how far it is from what the environment runs now.
What is live there now can't be picked. Press the button, such as **Deploy 1.4.1 to staging**.

The picker doesn't tag. To make a new release and deploy it, [ship](#ship) it.

Promoting deploys what is live on the environment before it: the same commit, and the same
artifact in `DASH_ARTIFACT`. Have the script report its artifact and skip its build when
`DASH_ARTIFACT` is set, so a promotion deploys the very same build.

### A release's build

A deploy of a release tag always waits for its release build:

- **Build still running**: the button reads **Deploy 1.4.1 once built**. The deploy waits as
  **Waiting for build**. It goes on once the build passes, and fails with why if the build fails,
  or if it runs over 6 hours.
- **No build starts**: a deploy you started, or shipped, goes on once that is clear. An environment
  that deploys releases on its own doesn't deploy it: the deploy fails, with why.
- **Build failed**: only admins may pick the tag, with **Deploy 1.4.1 anyway**.
- **Build passed**, or no build known (an untagged commit, a project not on GitHub): the deploy
  goes as usual.

Admins also get **Deploy anyway** for a waiting deploy, on its card or in its pane, to deploy at
once. A promotion doesn't wait: what it deploys was checked on its way into the chain.

When a newer deploy to the environment is waiting, queued, running or live, an older waiting one is
cancelled ("superseded by 1.4.1"). An older release never goes out after a newer one. A waiting
deploy survives a restart of Dash.

### The deploys

One deploy runs at a time per environment; the others wait in order. Below the cards are the
deploys, newest first. One opens in a pane at `/p/<project>/deploys/<id>` with who started it
("by ana", "by Claude for ana", "after a merge"), its phases (**Waiting for build**, **Awaiting
approval**, **Queued**, **Deploying**, **Verifying**, then **Live** or **Failed**), its checks, the
tasks it shipped, and its log with secrets masked. **Stop** stops a running deploy. **Cancel** takes
a queued or waiting one off. Each change to an environment is kept under **History** at the bottom
of **Project settings → Deploy**.

## Roles and approvals

Each environment says, in **Project settings → Deploy → Who and when**, who may do what. Planners
only look.

| Setting                     | Default for `production` | Default for the others |
|-----------------------------|--------------------------|------------------------|
| **Who may deploy**          | admins                   | members                |
| **Needs approval from**     | admins                   | no one                 |
| **Who may change settings** | admins                   | admins                 |

Each lets that role and the roles above it. Dash checks them on the hub, whatever sends the request.

- **Who may deploy** also may roll back. A rollback needs no approval, and a freeze doesn't stop it.
- **Needs approval from**: a deploy waits as **Awaiting approval** on the card, on **Releases** and
  in [**Needs you**](tasks.md#needs-you), until someone with that role presses **Approve** or
  **Reject**. You can't approve your own deploy, unless the org has one admin.
- **Who may change settings**: for anyone else the environment is read-only in **Project settings →
  Deploy**, which says why. So is one that names a role above yours.

A member may add an environment, or change a script, only when they own every runner the project
runs on.

## Requirements and freezes

Also under **Who and when**:

- **Tests must pass on the commit** (source **Main** only): Dash knows they did when a deploy of the
  commit ran them, or the project's GitHub Actions passed on it. Otherwise the deploy runs the
  project's **Test command** first. If they fail, nothing is deployed.
- **Freeze windows**: when nothing deploys. Weekly, or once:

  ```text
  fri 15:00 → mon 07:00
  2026-12-23 12:00 → 2027-01-02 00:00
  ```

  Add a note to say why. **Time zone** is where the times are read, such as `Europe/Stockholm`.
  Empty is UTC.

A blocked deploy is refused with the reason, and so is approving one.

## Checks

The script exiting with 0 means the deploy is *deployed*. The checks then decide whether it is
*live*. While they run, the deploy is **Verifying**. If one fails, the deploy is **Failed**. Set
them under **Checks**:

- **Health check path**: the path on the URL to ask for, such as `/healthz`. Needs a URL.
- **Expected status**: such as `200`. Empty passes any status below 500.
- **Timeout**: seconds to keep trying while the deploy comes up. Empty is 60.
- **Verify command**: smoke tests run after the health check, with `$DASH_URL`. Exit code 0 passes.
- **Soak time**: seconds to watch a deploy that passed before it is live. Empty: no soak.
- **Roll back on its own when the checks fail**: see [Roll back](#roll-back).

The checks run in that order, and the first that fails fails the deploy. With no URL, verify
command or soak time, a deploy is live once the script exits with 0.

## Roll back

A card shows **Roll back to <commit>** when the environment has a good deploy to go back to: the
newest earlier one that went live, of a commit that was never rolled back and isn't the live one.

A rollback is a deploy: it runs the script on the old commit with `DASH_ROLLBACK=1` and the old
deploy's artifact in `DASH_ARTIFACT`, ahead of queued deploys. Tick **Roll back on its own when the
checks fail** to roll back as soon as a deploy fails its checks.

## When a deploy fails

Dash sends a `deploy.failed` notification (see [Notifications](notifications.md)) and, when the
script ran, makes a draft task, **Fix failed deploy to <environment>**, with why and the end of
the log. Queue it when you want Claude to look into it.

## Where it runs

On a hub, a deploy runs on a runner of the project with the environment's labels. A Dash that isn't
a hub runs it on its own computer.

## Where it is live

Dash works out from its deploy records what each environment runs. **History → Commits** marks the
commit each environment runs, and a merged task says **Live in production since 4 Nov 2026**.
A [planning card](planning.md#status) says the same once all its work is live.

## From Claude

The chats' `dash_board` tools `list_deploys`, `deploy`, `rollback`, `promote` and `create_release`
(see [MCP](mcp.md#deploys)) act for the chat's user, with more limits: only to an environment whose
**Who may deploy** is **Members**, never approving, and with freezes and requirements holding.

## Upgrading

Earlier versions had six overlapping settings. Dash maps each environment onto **Source** and
**Deploys on its own** when it upgrades:

| Before                                          | Now |
|-------------------------------------------------|-----|
| Deploy trigger: each merge                      | **Source: Main**, **Deploys on its own** |
| Deploy trigger: manual                          | **Source: Main**, not on its own |
| Deploy trigger: each release tag                | **Source: Releases**, **Deploys on its own** |
| **Release tags only**                           | **Source: Releases**, not on its own |
| **Final releases only**                         | **Source: Releases**, **Include pre-releases** off |
| **Live on first** *x*                           | **Source: Promote from ▾ x**, not on its own |
| **Wait for build**                              | gone: a release deploy always waits for its build |
| **Build command**                               | joined to the **Deploy script**, and skipped when `DASH_ARTIFACT` is set |
| conflict warnings                               | gone |

Some environments change in ways to check. Dash lists them at the top of **Project settings →
Deploy**, under **Since environments got a source**, until you save a setting that settles them:

- **Never deployed on its own**: its old settings kept what it deployed on its own from ever
  deploying (a merge trigger that needed a release tag, or a commit live elsewhere first). It still
  deploys nothing on its own. Turn on **Deploys on its own** if you want it to.
- **Deployed release tags on its own after they were live elsewhere**: it promotes from that
  environment now, by hand. Turn on **Deploys on its own** to promote everything that goes live
  there, not only release tags.
- **Needed passing tests but doesn't take Main now**: **Tests must pass** applies to **Main**
  only. The release build, or the environment it promotes from, stands in for it.

An environment that already had a source is left as it is. The API still reads the old fields
(`trigger`, `release_tags_only`, `final_releases_only`, `wait_for_build`, `require_live_on`,
`build_command`) from older clients and maps them the same way, but never writes them.

## API

- `GET /api/releases`: one summary per project you can see (`?hide=<id>,<id>` leaves projects
  out): its `build`, the `unreleased` commits, the last `release_build`, `environments` in promote
  order, and `next_action`. Its `kind` is `fix_build`, `approve`, `deploy`, `promote`, `ship`,
  `release` or `none`. For `ship` and `release` it has the `version` and `commit` to send to `tags`,
  for `ship` also the `environment`, the others that deploy it (`also`) and who must approve
  (`approvers`), and `blocked` says why you can't.
  Read it again on the `ci.updated`, `deploy.updated` and `releases.updated` events.
- `POST /api/projects/{id}/tags` with `{"bump": "minor"}` or `{"version": "1.4.0"}`, and optional
  `sha` and `notes`: tag the tip of the default branch (or `sha`) and push. This is the one way to
  tag. You must be an owner or admin. The answer has the release, and in `deploys` those the
  environments that deploy on their own queued.
  Add `"ship_to": "staging"` to [ship](#ship) it: the release is deployed there too. It needs
  `version` and the full `sha`, not `bump`. When it can't ship, it tags nothing and answers `400`,
  `403` or `409` with why; `409` also when the tag exists, or a release has the commit already. In
  the answer, `deploys` starts with the deploy to `ship_to`. `ship_error` says why that one failed
  though the tag is pushed. The old field `deploy` gets `400`.
- `GET /api/projects/{id}/environments`: each environment with what is live, how far it is ahead of
  the others, its runners, and in `policy` what you may do there and what blocks a deploy.
- `GET /api/projects/{id}/environments/{env}/candidates`: what a deploy there may deploy, from its
  source, newest first. Each has `commit`, `subject`, `tag`, `prerelease`, `build` and `live`.
  With source `main`, `?tag=1.4.0` adds that release when it is older than the commits listed.
- `POST /api/projects/{id}/deploys` with `{"environment": "production", "commit": "<sha>"}`: queue
  a deploy. This is the one way to deploy. `commit` may be a tag, and must be one of the
  environment's candidates, or the deploy gets `409` with the reason. Source `main` with no
  `commit` deploys the tip; source `promote` takes no `commit`. A release whose build is running
  waits (`waiting_build`). If it failed, it gets `409` with `"code": "release_build"`. An admin can
  add `"anyway": true` to deploy either at once. The old fields `build` and `deploy` get `400`.
- `GET /api/projects/{id}/deploys?environment=`: the deploys, newest first. `trigger` is `user`,
  `agent`, `merge`, `release`, `promote` or `auto_rollback`. `GET /api/deploys/{id}` has the log;
  `DELETE` cancels or stops it; `POST /api/deploys/{id}/approve`, `/reject` and `/rollback` act on it.
- `GET /api/projects/{id}/ci/releases` (`?tag=1.4.0`): the saved release builds.
- `GET /api/projects/{id}/environments/upgrade-notes`: what the [upgrade](#upgrading) changed, as
  `{"environment", "kind"}`. `kind` is `never_deployed`, `no_longer_automatic` or `tests_dropped`.

The environments are the `environments` field of `PATCH /api/projects/{id}` and of the
`update_project` tool: a list of `{"name", "deploy_command", "runs_on", "url", "health_path",
"health_status", "health_timeout", "verify_command", "soak", "auto_rollback", "deploy_role",
"approve_role", "settings_role", "require_tests", "freezes", "time_zone", "source",
"promote_from", "include_prereleases", "auto_deploy"}`, which replaces the project's environments.
`source` is `main`, `releases` or `promote`. Roles are `member`, `admin` or `owner` (`approve_role`
also `none`). `freezes` is a list of `{"from", "to", "note"}`.

Planners may use the `GET` routes, without the deploys' logs.
