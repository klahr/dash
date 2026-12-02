# Releases

**Releases** is where a project goes from a commit to production: its builds, its release tags,
and its deploys. It has two parts:

- [The Releases page](#the-releases-page): every project on one page, a row each.
- [The pipeline](#the-pipeline): one project's [build](#build), [release](#tag-a-release) and
  [environments](#environments), in a pane beside the list.

Your own scripts do the deploying. Dash runs them on a runner, tells them what they deploy, and
keeps a record of each deploy, so you can see what is live where.

To connect a project to GitHub and set up its CI, see [GitHub](github.md) and
[Builds](github.md#builds). To release Dash itself, see [Dash's releases](dash-releases.md).

## The Releases page

### Open it

- Click **Releases** in the sidebar, under **Organization**. On a phone it is in the menu.
- Or press <kbd>g</kbd> <kbd>r</kbd>.
- Or click the build count in the top bar, such as **1 failing** or **2 running**. It shows while
  a project's build on the default branch fails or runs.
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

A project with CI but no environments shows only its build column, and its environment cells stay
empty. A project with neither isn't listed: give it a GitHub repository (see [GitHub](github.md)),
or add [environments](#environments) in **Project settings → Deploy**.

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

### Show and hide projects

**Projects** above the list is the same filter as on **All projects**, and hides the same
projects. See [Show and hide projects](all-projects.md#show-and-hide-projects). On
`/p/<project>/releases`, **All projects** shows every project again.

## The pipeline

Click a row to open the project's pipeline in a pane beside the list (full screen on a phone,
with **Back**). Close it with the X, or <kbd>Esc</kbd>. On the page, <kbd>j</kbd> and <kbd>k</kbd>
move between the rows and <kbd>Enter</kbd> opens one.

You also get there from:

- <kbd>g</kbd> <kbd>d</kbd> for the open project, at **Environments**.
- `:ci`, or **Builds…** in the **▾** menu beside **Run**, at **Build**. So does the ring on the
  project in the sidebar while a build runs.
- **Releases →** in **History**.
- A deploy waiting for approval on **Needs you**: **Open on Releases**.

Its address is `/p/<project>/releases/pipeline`, or `/releases/<project>` from every project's
page. Old addresses of **History → Deploys** open it too.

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

Below the strip are three sections: [Build](#build), **Release** ([Tag a release](#tag-a-release))
and [Environments](#environments).

## Build

The **Build** section shows the default branch's GitHub Actions runs, newest first. It shows for
a project on GitHub. To set up the workflows, see [Builds](github.md#builds).

- A running build shows a bar and how long it has left, such as "about 3m left". See
  [How long a build takes](#how-long-a-build-takes).
- **Ask Claude to fix it** queues a task to find out why the build failed and fix it.
- **Retry failed jobs** runs the failed jobs again on GitHub. **Re-run build** runs a build that
  passed again.
- **Check now** reads the builds from GitHub now.
- **Deploy…** is on the newest commit that passed, and on a release whose build passed. See
  [Deploy from a build](#deploy-from-a-build).

Outside the pipeline, a build shows here:

- **Running**: a small pulsing ring beside the project's name in the sidebar. Hover it to see the
  branch ("Build running on main"). Click it to open the pipeline at **Build**.
- **Running or failing, in any project**: the top bar counts them, such as **1 failing** or
  **2 running**. Click it to open **Releases**.
- **Failing**: the **▾** beside **Run** in the header gets a red dot, and **Builds…** in its menu
  says **Build failing**, in red.
- **Passing**: nothing shows.

### How long a build takes

The estimate is the median time of the workflow's last 10 successful runs: those listed, and
those of the last 5 release builds before the one building now. So a workflow that runs only on
release tags gets a bar from the second release on. With no successful run to go by, there is no
bar. A build that takes longer than that says **longer than usual**.

### When a build fails

Dash queues a task asking Claude to fix it ("Fix failing build: …"), unless **Project settings →
Approval & push → Fix failed builds automatically** is off. The task shows as made by Dash. On a
hub it runs on the runners of a member: who turned that setting on, else who added the project,
else the org's owner ([whose work a runner does](several-computers.md#whose-work-a-runner-does)).

A project has one such task at a time. If the build fails again while it is open, Dash waits for
it to end (merged, closed, or finished without changes because the failure was flaky). If that
newer build is still the newest one and still failing then, Dash queues a fix for it. If a newer
build of the same workflow is already running, Dash waits for that build instead of fixing the
older failure.

### Release builds

Dash also follows the workflow runs a release tag starts: the ones it pushed, and tags pushed
outside it (from a terminal, on GitHub, or by an agent's `git push`). A run for a tag in the
project's [tag format](#tag-format) is a release build.

- The project's row in the sidebar shows the pulsing ring ("Building v1.2.3").
- **Builds…** in the **Run ▾** menu says **Release v1.2.3 failed** for a failed release.
- The **Build** section shows it building, published (with a link to the GitHub release) or
  failed, with **Ask Claude to fix it** for a failure.

Without a webhook, Dash checks a release build every 15 seconds. On a hub with a working
[GitHub webhook](github-webhooks.md), GitHub tells Dash, and it checks only every 3 minutes.

Dash saves each release tag's build state: building, published, failed, or no workflow started,
with its runs. After a restart it shows the latest release again and goes on following a build
that is still running.

### Deploy from a build

**Deploy…** in the **Build** section is on the release when its build passed, and on the newest
commit on the default branch whose every workflow passed. Press it and pick an environment. An
environment you may not deploy to, or one that is frozen, is greyed out with the reason.

- A release opens the **Deploy to <environment>** picker with its tag chosen.
- An untagged commit asks you to confirm, as **Deploy to…** in **History** does.
- If every environment only deploys release tags, choose **Tag a release first…** instead.

Approvals and freezes apply as anywhere else.

## Tag a release

A release is a git tag in the project's [tag format](#tag-format), such as `1.4.0`. Only the
organization's owners and admins, who may push, can tag releases.

### From the pipeline

The pipeline's **Release** section is the main place to tag. It tags the tip of the default
branch, as origin has it:

1. Pick **Patch**, **Minor** or **Major**, or type another version. Tick **Pre-release** for a
   release candidate (see [Pre-releases](#pre-releases)).
2. Edit the notes.
3. Check the warnings and where the tag deploys.
4. Press **Tag … and push**.

Dash fetches origin's tags first, then offers the next patch, minor and major version after the
latest release tag (the highest version, not the newest tag), or 0.1.0 for the first one. A tag
that already exists, here or on origin, is refused.

The notes start out as the Dash tasks merged since the previous release: each task's title and
Claude's summary of it. Edit them freely. They become the tag's message.

Warnings say when to wait, such as a commit whose build isn't green, or tasks still running.

The section lists the environments that deploy the tag on their own (see [Triggers](#triggers)),
with production-like ones called out: those whose deploys need an approval, and those named
`production` or `prod…`. The button names them too, such as **Tag 1.4.1 · deploys to staging,
production**. With none, it says **Tag 1.4.1 · nothing deploys**: the tag is only pushed.

Confirming creates an annotated tag (`git tag -a <tag> <sha>`) and pushes it
(`git push origin <tag>`). Dash then follows its [release build](#release-builds).

### Tag an older commit in History

To tag a commit other than the tip of the default branch, use **History**:

1. Open **History → Commits** (the commit graph of the branch tasks land on).
2. Click a commit, or move to it with <kbd>j</kbd> and <kbd>k</kbd>. It opens in a pane beside the
   graph (full screen on a phone): its message, author, parents and changed files.
3. Choose **Tag release…** in the pane's head.

It offers the same versions, notes, warnings and environments as the pipeline's **Release**
section. The tag shows up in the graph. Commits origin doesn't have yet (the dimmed "Not pushed
yet" rows) can't be tagged: push first.

### Tag while you deploy

**Deploy…** on an environment can also tag the tip of the default branch and deploy it in one
step. See [Tag a new release from the picker](#tag-a-new-release-from-the-picker).

### Where the tag is made

For a project on another computer, the tag is made and pushed there, in its own clone. On a hub,
a runner makes and pushes the tag, and the hub follows its build.

Dash fetches origin's tags along with its default branch, and when **History** is shown, so tags
pushed from elsewhere appear too.

### Tag format

Each project names its tags with a format, in **Project settings → Deploy → Release tags → Tag
format**: `X`, `Y` and `Z` stand for the major, minor and patch version (each exactly once, in that
order) and anything else is kept as it is, e.g. `X.Y.Z` (the default), `vX.Y.Z`, `release-X.Y.Z`
or `app/X.Y.Z`. It must make a valid git tag name. Tags in another format are ignored when working
out the latest version. A tag may carry a semver pre-release right after the patch number:
`1.4.1-rc.1`, `v2.0.0-beta.2` (see [Pre-releases](#pre-releases)). Build metadata (`+build.5`)
isn't supported.

To tag `v1.2.0` rather than `1.2.0`, set the format to `vX.Y.Z`. With the default `X.Y.Z`, a
version typed as `v1.2.0` is refused rather than tagged as `1.2.0`. A bare `1.2.0` gets the
format's prefix, so it tags `v1.2.0` under `vX.Y.Z`.

If the repository has a GitHub Actions workflow that runs on pushed tags (`on.push.tags` in
`.github/workflows/*.yml`) and the format's tags wouldn't match it, the settings say so and offer a
matching format: with `X.Y.Z` and a workflow on `v*`, pushing a tag wouldn't start the release.

### Pre-releases

A pre-release is a release candidate to try before the final release, such as `1.4.1-rc.1`. Dash
orders tags as semver does: `1.4.1-rc.1` < `1.4.1-rc.2` < `1.4.1-rc.10` < `1.4.1`, and
`beta` < `rc`.

To tag a pre-release:

1. Tick **Pre-release**. **Patch**, **Minor** and **Major** turn into their first release
   candidate, e.g. `1.4.1-rc.1`.
2. Pick one and tag it as usual.

When the latest tag is a pre-release, the choices start with:

- **Next pre-release**: `1.4.1-rc.2` after `1.4.1-rc.1`.
- **Final release**: `1.4.1`. Its notes cover every task merged since the last final release
  (`1.4.0`), not only those since the release candidate.

**Minor** and **Major** are still offered, and **Other** takes any version, such as `1.4.1-beta.1`.
With `{"bump": "patch"}`, a pre-release's patch is its final release (`1.4.1-rc.2` → `1.4.1`), as
npm's semver does.

The release that shipped a commit (a card's "Shipped in") is the first final release that has it,
or a pre-release while no final release has it yet.

Pushing a pre-release tag starts the release workflow when its tag filter matches it:
`[0-9]+.[0-9]+.[0-9]+*` and `v*` do, `v[0-9]+.[0-9]+.[0-9]+` doesn't. Environments that deploy
each release tag deploy pre-releases too, unless they take
[final releases only](#final-releases-only).

### From Claude or the API

A release can also be tagged with `POST /api/projects/{id}/tags` (see [API](#api)) or the
`create_release` tool ([MCP](mcp.md)).

## Environments

An environment is a place the project is deployed to, such as `production` or `staging`. Add
them in **Project settings → Deploy**. Each has:

- **Name**: a lowercase word (`a-z`, `0-9`, `-`, `_`), up to 32 characters.
- **Deploy command**: a bash script, one line or several.
- **Build command** (optional): runs first. If it fails, the deploy stops there.
- **URL** (optional): where the environment is reached. Its health is checked once the deploy
  command is done.
- **Runs on** (on a hub): the runner labels its deploys run on. Empty runs on any runner the
  project runs on. See [Where deploys run](several-computers.md#where-deploys-run).
- **Checks** (optional): what decides that a deploy is live. See [Checks](#checks).
- **Who and when**: who may deploy, approve and change settings, whether it deploys on its own,
  what a deploy needs first, and freeze windows. See [Roles and approvals](#roles-and-approvals)
  and [Triggers](#triggers).

The environments are settings kept by Dash. Nothing goes in the repository.

A project that had a **Deploy command** before environments now has one environment,
`production`, with that command and its **Deploy runs on** labels.

**Settings…** in the pipeline's **Environments** section opens **Project settings → Deploy**.

## Deploy

The pipeline's **Environments** section has a card for each environment:

- what is live there, since when, and its version. A deploy of a release tag shows the tag and
  its commit, such as `1.4.0 (a1b2c3d4)`;
- what deploys there on its own: "Deploys each merge to the default branch" or "Deploys each
  release tag";
- how far it is ahead of the others ("staging is 3 commits ahead of production");
- a deploy that is running or queued;
- on a hub, the runners its deploys may run on, and a warning when none of them can.

A card has **Deploy…**, **Promote**, **Roll back** and **Approve**, when they apply. When
**Deploy…** is greyed out, the card says why: your role, or a freeze.

### Deploy a release

Press **Deploy…** on a card to pick what to deploy. The picker lists the project's release tags,
newest first. Each shows its commit and how far it is from what the environment runs now, such as
"4 commits ahead of production", "2 commits behind production" or "live on production now". Press
**Deploy** to deploy it.

Each tag also shows its [release build](#release-builds):

- **Building**: the runs haven't finished. The picker updates it while it is open.
- **Build passed**: they all passed.
- **Build failed**: one of them failed.
- **No build found**: Dash knows of no runs of the tag (none ran, or the project isn't on GitHub).

Click the state to open the runs on GitHub. A requirement the tag doesn't meet refuses the
deploy, with the reason.

### A release whose build isn't done or failed

Every deploy you start yourself checks the release build of what it deploys: **Deploy…**,
**Deploy to…** in **History**, **Promote**, **Deploy again** and **Deploy…** under **Build**. It is
the same rule as [Wait for the release build](#wait-for-the-release-build), whatever that setting
says:

- **Build still running**: Dash asks. Press **Wait, then deploy** to record the deploy as
  **Waiting for build**. It shows on the environment's card, in the list and in its pane, with the
  build's state. It goes on once the build passes, and fails with why if the build fails. Press
  **Deploy now** to deploy without waiting.
- **Build failed**: Dash says so, names the workflows that failed, and links to the build on GitHub
  Actions. Nothing deploys unless you press **Deploy anyway**.
- **Build passed**, or no build known (an untagged commit, a project not on GitHub): the deploy
  goes as usual.

### Tag a new release from the picker

When `origin/main` (the default branch) has commits after the newest release tag, the picker also
offers **New release from origin/main**, such as "3 commits since 1.4.0". Choose it to:

1. Pick **Patch**, **Minor**, **Major**, or **Other** and type a version. Other is checked against
   the tag format, and a tag that exists already is refused. Tick **Pre-release** to tag a release
   candidate such as `1.4.1-rc.1`.
2. Edit the notes, as in [Tag a release](#tag-a-release). The same warnings show.
3. Check where the tag deploys. A release tag is project-wide: the picker lists every environment
   it deploys to, by name. That is this environment, plus each one set to **Deploys on its own →
   On each release tag**.
4. Press the button. It names the same environments, such as **Tag 1.4.1 · deploys to staging,
   production**. Dash tags the commit, pushes the tag, and deploys it to each of them. The
   environment's build command builds it.

An environment that deploys each release tag on its own gets one deploy of the tag, never two. One
set to deploy final releases only is left out for a pre-release such as `1.4.1-rc.1`, and the
picker says so.

When the tip of the default branch is tagged already, there is no new release to make, and the
picker only lists the tags. With no release tag yet and nothing to tag, the picker offers **Tag
release…**, which goes to the pipeline's **Release** section.

Only the org's owners and admins can tag a release. Others who may deploy still see the tags and
**Promote**, with a note on why they can't make a release. Dash checks this on the server too.

### Promote

The environments form a chain, in the order **Promote** follows (such as `staging` → `production`).
The **Environments** section shows the chain above the cards, with the version live on each, such as
`staging 1.4.1 → production 1.4.0`. **Promote** sends a release one step along it. The hint below
says where the order comes from:

- **Live on first**: an environment that needs another's commits live first comes right after it.
- Otherwise, the order of the environments in **Project settings → Deploy**.

Change either one to change the chain. Nothing is promoted from `production`, so the chain ends
there. With no chain (one environment, or `production` listed first), nothing is shown.

- On the **first** environment of the chain, **New release** is at the top of the picker.
- On a **later** one, **Promote 1.4.0 from staging** is at the top when the environment before it
  runs something newer. **Direct release from origin/main** is still there, lower down, for a
  hotfix that skips the chain.

So the usual path is: tag once on `staging`, then promote to `production`.

**Promote to <environment>** on a card deploys what is live there to the next environment: the
same commit, and the same artifact in `DASH_ARTIFACT`. The build command doesn't run. Have the
build or deploy script report its artifact (see [The script contract](#the-script-contract)), so a
promotion deploys the very same build.

### Deploy a commit from History

To deploy a commit that isn't a release, open it in **History** and press **Deploy to…** in its
pane. Pick an environment. An environment you may not deploy to, or one that only deploys release
tags while the commit has none, is listed as unavailable, with the reason. Dash then asks you to
confirm. For a tagged commit it names the tag ("Deploy 1.4.0 (a1b2c3d4) to production?"). For an
untagged one it says so: "a1b2c3d4 isn't tagged; deploy it to production anyway?". This and the
pipeline's **Build** section are the only places in the app to deploy an untagged commit.

### The deploys

One deploy runs at a time per environment. The others wait in the queue in order.

Below the cards are the deploys, newest first. A deploy opens in a pane over the pipeline (full
screen with **Back** on a phone). Close it with the X, or <kbd>Esc</kbd>, to go back to the
pipeline. Its address is `/p/<project>/deploys/<id>`. The pane shows:

- the commit, with its release tag when it has one (`1.4.0 (a1b2c3d4)`), and the deploy it
  replaced;
- who or what started it ("by ana", "by Claude for ana", "after a merge", "for release 1.4.0"),
  with the task a merge or Claude deployed for, the runner it ran on, its exit code;
- its phases and how long each took: **Waiting for build** (see
  [Wait for the release build](#wait-for-the-release-build)), **Awaiting approval** (when it needs
  one), **Queued**, **Building**, **Deploying**, **Verifying**,
  then **Live** or **Failed**. A live deploy becomes **Replaced** when the next one goes live, or
  **Rolled back** when a rollback replaces it;
- how its checks went;
- the tasks and Planning cards it shipped: those the commits since the previous deploy name;
- its log, with secrets masked. While it runs, the log's heading says how long it has left, such
  as "about 3m left". The estimate is the median time the environment's last 10 successful
  deploys of the same kind took to go live. Promotions and rollbacks skip the build, so they are
  timed apart. With no successful deploy yet, there is no estimate. Past the usual time, it says
  "taking longer than usual".

**Deploy again** deploys that deploy's commit again. **Stop** stops a running deploy where it
runs. **Cancel** takes a queued or waiting one off the queue. You may stop or cancel your own
deploys, and others' where you may deploy.

## Roles and approvals

Each environment says, in **Project settings → Deploy → Who and when**, who may do what. The roles
are the org's: owner, admin, member. Planners only look.

| Setting                     | Default for `production` | Default for the others |
|-----------------------------|--------------------------|------------------------|
| **Who may deploy**          | admins                   | members                |
| **Needs approval from**     | admins                   | no one                 |
| **Who may change settings** | admins                   | admins                 |

Each lets that role and the roles above it. Dash checks them on the hub, whatever sends the request.

- **Who may deploy** also may roll back. A rollback needs no approval, and a freeze or a
  requirement doesn't stop it.
- **Needs approval from**: a deploy waits as **Awaiting approval** on the environment's card, in
  the list, on its row on the **Releases** page, and in [**Needs you**](tasks.md#needs-you) of
  everyone who may approve it. Someone with that role presses **Approve** (it is queued) or
  **Reject** (it doesn't run; they may say why). You can't approve your own deploy, unless the
  org has only one admin.
- **Who may change settings**: changing or removing an environment needs it. You can't set a role
  above your own.

## Triggers

**Who and when → Deploys on its own** says what deploys to an environment besides someone pressing
**Deploy**:

- **No, only when someone deploys** (the default).
- **On each merge to the default branch**: each task Dash merges, here or as a pull request merged
  on GitHub, deploys its merged commit. While one such deploy still waits to start (queued, or
  awaiting approval), the next merge moves it on to the newer commit instead of queueing another.
- **On each release tag**: each release tagged in the pipeline's **Release** section, with **Tag
  release…** in **History**, **Deploy… → New release** or `create_release` (see
  [Tag a release](#tag-a-release)) deploys the tagged commit. Pre-release tags such as
  `1.4.1-rc.1` deploy too, unless the environment takes
  [final releases only](#final-releases-only).

A release tag is a tag in the project's tag format. Set it in **Project settings → Deploy →
Release tags → Tag format**, under the environments (see [Tag format](#tag-format)).

A triggered deploy goes through the same queue, requirements, approvals and freezes as one you
start. One that a freeze or a requirement blocks is recorded as **Failed**, with the reason, so the
list shows it didn't go. Dash records what started it: the merged task, or the tag and who tagged
it.

On a hub, the hub triggers the deploys: it keeps the records. A typical setup deploys `staging` on
each merge and `production` on each release tag, with **Live on first** set to `staging`.

### Settings that keep a trigger from deploying

Some settings together mean the trigger never deploys. Dash still saves them. **Project settings →
Deploy** shows a warning beside the setting as soon as you choose it, and the environment's card in
the pipeline says the same:

- **On each merge** with **Deploys: release tags only**: a merged commit has no release tag, so
  merges deploy nothing. Untick **Deploys: release tags only**, or deploy **On each release tag**.
- **On each merge** with **Live on first**: a merged commit is new, so it was never live on the
  other environment, and its deploy is refused. Set **Deploys on its own** to **No** and use
  **Promote**, or clear **Live on first**.
- **On each release tag** with **Live on first** set to an environment that also deploys each
  release tag: both deploys are asked for at once, so the tag isn't live there yet, and the deploy
  is refused. Set the other environment to deploy each merge, or clear **Live on first**. When only
  this environment has **Wait for the release build before deploying**, there is no warning: the
  other one has time to go live first.

### Wait for the release build

A release tag's deploy starts as soon as the tag is pushed. If your release workflow publishes what
the deploy needs (an image, a package), the deploy can start before it is there. To wait for it:

1. Open **Project settings → Deploy**.
2. Under **Who and when**, set **Deploys on its own** to **On each release tag**.
3. Tick **Wait for the release build before deploying**. It is off by default.

Then a release tag's deploy shows as **Waiting for build** on the environment's card and in the
list. The deploy goes on, or fails, as soon as Dash learns that the tag's GitHub Actions runs
ended. With a [GitHub webhook](github-webhooks.md) that is within seconds of the build ending.
Dash also looks at waiting deploys every 15 seconds, or every 3 minutes while the project's webhook
works:

- When they all pass, the deploy goes on as any deploy: the requirements, the freezes, an approval,
  then the queue.
- When one fails, it doesn't deploy. The deploy is recorded as **Failed** with why ("the release
  build of 1.4.0 failed (Release), so it didn't deploy"), and you get a notice, as for any failed
  deploy.
- When no workflow ran for the tag, when Dash finds no build of it within 15 minutes, or when the
  build doesn't finish within 6 hours, it doesn't deploy either, and says why.
- When a newer deploy to the environment is waiting, queued, running or live, the older one is
  cancelled ("superseded by 1.4.1, a newer deploy to production"). An older release never goes out
  after a newer one.

A waiting deploy survives a restart of Dash. **Cancel** in its pane takes it off. Turning the
setting off lets the waiting release-tag deploys go at once. A deploy you start yourself waits only
when you choose **Wait, then deploy** (see
[A release whose build isn't done or failed](#a-release-whose-build-isnt-done-or-failed)), and the
setting doesn't change that.

### Final releases only

By default an environment that deploys each release tag deploys pre-releases (`1.4.1-rc.1`) as
well as final releases (`1.4.1`). To try release candidates on `staging` but deploy only final
releases to `production`:

1. Open **Project settings → Deploy**.
2. For `production`, under **Who and when**, set **Deploys on its own** to **On each release tag**.
3. Tick **Final releases only**. It is off by default.

Then a pre-release tag doesn't deploy there on its own. You can still deploy one yourself with
**Deploy…**, or by tagging it in that environment's **Deploy…** picker. A pre-release tag counts as a
release tag for [Release tags only](#release-tags-only).

## Release tags only

Tick **Deploys: release tags only** under **Who and when** to have an environment take only
commits with a release tag. It is off by default. While it is on, Dash refuses any other commit,
whatever asks: **Deploy again**, History's **Deploy to…**, **Promote**, the API and the `deploy`
tool. The error says why: "production only deploys release tags; a1b2c3d4 isn't tagged".

- **A release tag's own deploy** (**Deploys on its own → On each release tag**) always goes.
- **Roll back** goes when the commit it goes back to has a release tag. A commit deployed before
  the setting was on may have none: then the rollback is refused, and the error says so. Deploy a
  release tag instead.
- **Deploys after a merge** don't start while it is on, even with **On each merge to the default
  branch** set. The settings and the environment's card say so (see
  [Settings that keep a trigger from deploying](#settings-that-keep-a-trigger-from-deploying)).

The runner checks again when a deploy starts, so a deploy queued before the setting was on doesn't
go either.

## Requirements and freezes

Also under **Who and when**:

- **Tests must pass on the commit**: Dash knows they did when a deploy of the commit ran them, or
  the project's GitHub Actions passed on it. Otherwise the deploy runs the project's **Test
  command** first, in its checkout; if they fail, nothing is built or deployed.
- **Live on first**: another environment the commit must have been live on, such as `staging`.
  Deploy to it with **Promote** from that environment, or **Deploy again** on a deploy of a commit
  that was live there.
- **Freeze windows**: when nothing deploys. Weekly, as a day and a time:

  ```text
  fri 15:00 → mon 07:00
  ```

  or once, as dates:

  ```text
  2026-12-23 12:00 → 2027-01-02 00:00
  ```

  Add a note to say why. **Time zone** is where the times are read, such as `Europe/Stockholm`.
  Adding a freeze window fills in your browser's. Empty is UTC.

A blocked deploy is refused, with the reason: "production is frozen until Mon 23 Nov 07:00
(Europe/Stockholm): weekend". Approving one is refused the same way. A deploy whose turn comes
during a freeze fails with the reason.

## Where it is live

Dash works out from its deploy records what each environment runs, so it shows:

- in **History → Commits**, a marker with the environment's name on the commit each environment
  runs, and on other commits a marker for each environment they were deployed to, with how that
  deploy went (failed, rolled back…). An open commit lists its deploys; click one to open it over
  the project's pipeline on **Releases**;
- on a merged task, **Live in production since 4 Nov 2026** (production when it is live there,
  else the environment furthest along; point at it to see all of them);
- on a [planning card](planning.md#status), the same once all its work is live.

A task is live in an environment once a deploy that shipped it (its commit names the task, see
the deploy's pane) went live there, and until a rollback goes back to before it. This works on a
hub whose projects live on runners: the hub holds the records.

## From Claude

The chats' `dash_board` tools deploy too (see [MCP](mcp.md#deploys)): `list_deploys`, `deploy`,
`rollback` and `promote`. Claude acts for the chat's user, with more limits:

- it may deploy, roll back and promote only to an environment whose **Who may deploy** is
  **Members**, whatever the user's role;
- it can never approve or reject a deploy: its deploys wait for a person where approval is needed;
- freezes and requirements hold its deploys like anyone's.

A shell chat asks you before each `deploy`, `rollback` and `promote`; a read-only chat only has
`list_deploys`. Claude's deploys show "by Claude for <you>". Your own rule on approvals holds: in
an org with more than one admin, someone else approves the deploys Claude makes for you.

## Settings history

Each change to an environment is kept: who made it, when, and each setting before and after.
See **History** at the bottom of **Project settings → Deploy**.

## Checks

The deploy command exiting with 0 means the deploy is *deployed*. The checks then decide whether
it is *live*. While they run, the deploy is **Verifying**. If one fails, the deploy is **Failed**,
though the environment may now run it. Set the checks in **Project settings → Deploy**, under
**Checks**:

- **Health check path**: the path on the environment's URL to ask for, such as `/healthz`. Empty
  asks for the URL itself. The check needs a URL.
- **Expected status**: the HTTP status it wants, such as `200`. Empty passes any status below 500.
- **Timeout**: how long, in seconds, the check keeps trying while the deploy comes up. Empty is 60.
- **Verify command**: smoke tests, a bash script run after the health check, in the same checkout.
  It gets the URL as `$DASH_URL`. Exit code 0 passes.
- **Soak time**: how long, in seconds, to watch a deploy that passed before it is live. Its health
  is checked again every 15 seconds. Empty: no soak.
- **Roll back on its own when the checks fail**: see [Roll back](#roll-back).

A verify command, for example:

```sh
curl -fsS "$DASH_URL/api/status"
npm run smoke -- --base-url "$DASH_URL"
```

The checks run in that order: health check, verify command, soak. The first that fails fails the
deploy. With no URL, verify command or soak time, a deploy is live once its deploy command exits
with 0.

## Roll back

A card shows **Roll back to <commit>** when the environment has a good deploy to go back to. So
does the pane of the deploy it would replace. Dash picks the last good deploy: the newest one
before it that went live, of a commit that was never rolled back, and of another commit than the
one it replaces.

It replaces what the environment may be running now: the live deploy, or a newer one that failed
its checks.

A rollback is a deploy. It runs the environment's commands on the old commit, with
`DASH_ROLLBACK=1` and the old deploy's artifact in `DASH_ARTIFACT`. It goes ahead of queued
deploys, and is checked like any other. Once it is live, the deploy it replaced is **Rolled back**.

Tick **Roll back on its own when the checks fail** to have Dash roll back as soon as a deploy fails
its checks. A deploy whose build or deploy command fails isn't rolled back, nor is a rollback.

## When a deploy fails

Dash sends a `deploy.failed` notification, to the browsers and webhooks that want it (see
[Notifications](notifications.md)). A deploy you cancel or stop doesn't notify.

A deploy whose scripts ran also gets a draft task, **Fix failed deploy to <environment>**. Its
prompt says why the deploy failed and which checks failed, with the end of the log. The whole log
is attached, with secrets masked. The deploy's pane links to it. While that task is still a draft,
the next failure in the same environment updates it, instead of adding another. Queue the task when
you want Claude to look into it.

## Where it runs

On a hub, a deploy runs on a runner of the project with the environment's labels, for the person
who started it: one of their own runners, or a shared one. A Dash that isn't a hub runs it on its
own computer.

There, Dash keeps a checkout of the project for each environment, under its data folder
(`deploys/<project>/<environment>`). Each deploy checks out the commit in it, then runs the build
and deploy commands there. Files git ignores (installed dependencies, build caches) stay between
deploys. The project's own checkout is never touched.

## The script contract

The build and deploy commands get these environment variables:

| Variable           | Value                                                        |
|--------------------|--------------------------------------------------------------|
| `DASH_ENV`         | the environment's name                                       |
| `DASH_COMMIT`      | the commit deployed                                          |
| `DASH_PREV_COMMIT` | the commit live before (empty for the first deploy)          |
| `DASH_ARTIFACT`    | the artifact to deploy again, on a rollback or a promotion   |
| `DASH_DEPLOY_ID`   | the deploy's id                                              |
| `DASH_ROLLBACK`    | `1` on a rollback; unset otherwise                           |
| `DASH_URL`         | the environment's URL (the verify command: the deploy's)     |
| `DASH_OUTPUT`      | a file the script may write results to                       |

A script may write `key=value` lines to `$DASH_OUTPUT`. Dash keeps these:

```sh
echo "url=https://staging.example.com" >> "$DASH_OUTPUT"
echo "version=1.4.2" >> "$DASH_OUTPUT"
echo "artifact=web-1.4.2.tar.gz" >> "$DASH_OUTPUT"
```

`url` replaces the environment's URL for this deploy (and is the one checked). A script that
ignores all of this still works.

## Secrets

Secrets stay on the runners. An environment that needs secrets gets a file on each runner that
deploys it. The file is optional: with none, deploys run with no extra secrets, and Dash doesn't
warn.

```sh
mkdir -p ~/.dash/env
chmod 700 ~/.dash/env
cat > ~/.dash/env/production.env <<'EOF'
API_TOKEN=…
DATABASE_URL=postgres://…
EOF
chmod 600 ~/.dash/env/production.env
```

One `KEY=VALUE` per line. `export ` before a key and quotes around a value are allowed; blank
lines and `#` comments are skipped. The file is named after the environment.

The build and deploy commands get these as environment variables. The runner masks their values
(those of 4 characters or more) in the log before it sends it to the hub.

The hub never sees the values. A runner only tells it which environments it has a file for.

## API

- `GET /api/releases`: one summary per project you can see, as on the all-projects board.
  `?hide=<id>,<id>` leaves projects out, as the **Projects** filter does. A project with
  neither builds (a GitHub remote) nor environments is left out. Each has:
  - `build`: the default branch's build. `state` is `passed`, `failed`, `running` or `none`, with
    `failed_job`, `at` (when it ended, or started while it runs), `eta` and the run's `url`. No
    `build` without a GitHub remote.
  - `unreleased`: `commits` on the default branch since the last release `tag`.
  - `environments`, in promote-chain order: the `version` live there, `live_since`, and `state`:
    `up_to_date`, `behind` (`behind` commits behind `from`), `waiting_build`,
    `awaiting_approval` (`can_approve` says whether you may), `deploying`, `failed` or `none`.
    `deploy` is the deploy the state is about.
  - `next_action`: `kind` is `fix_build`, `approve` (`environment`, `deploy`, `version`),
    `promote` (`version` from `from` to `environment`), `release` (`from` the last tag) or `none`,
    in that order of precedence.

  It reads only what Dash keeps: the commit counts are made in the background, and are `null`
  until then. Read it again on the `ci.updated`, `deploy.updated` and `releases.updated` events.
- `GET /api/projects/{id}/ci/releases`: the release builds Dash saved, newest first (`?limit=`,
  default 50). With `?tag=1.4.0`, the one for that tag (`state`: `building`, `published`,
  `failed` or `no_build`, with its `runs`).
- `POST /api/projects/{id}/tags` with `{"bump": "minor"}`, `{"version": "1.4.0"}` or
  `{"version": "1.4.1-rc.1"}`, and optional `sha` and `notes`: tag the tip of the default branch
  (or `sha`) and push the tag. Add `"deploy": "staging"` to deploy it to `staging` too. You need
  to be an owner or admin, and allowed to deploy there; a freeze refuses it. Both are checked
  before the tag is made. The answer has the release, the `deploy`, and `triggered: true` when the
  environment's own release trigger made that deploy. If the tag was pushed but the deploy was
  refused (a requirement it doesn't meet), `deploy_error` says why.
- `GET /api/projects/{id}/environments`: each environment with what is live, what runs, how far
  it is ahead of the others, (on a hub) its runners, and in `policy` what you may do there, what
  blocks a deploy, the deploys awaiting approval and where **Promote** goes. `policy.promote_from`
  is the environment before it in the chain, and `policy.promote` (`{"from", "deploy",
  "blocked"}`) what is live there when it is ahead of what is live here.
- `GET /api/projects/{id}/deploys?environment=`: the deploys, newest first, without logs. A
  deploy's `trigger` is what started it: `user`, `agent` (Claude), `merge`, `release`,
  `auto_rollback`; `trigger_ref` the task, tag or rolled-back deploy behind it.
- `GET /api/projects/{id}/deploys/live`: what is live where. `environments` has each
  environment's live `commit`, `deploy` and `since`; `tasks` maps a task id to the environments
  it is live in (`{"environment", "since"}`).
- `GET /api/projects/{id}/deploys/tags?environment=production`: the release tags, newest first
  (at most 30), as `{"tag", "commit", "compared", "ahead", "behind"}`: the commits the tag has that
  the environment's live commit (`live`) hasn't, and the other way round. With `?commit=<sha>`
  instead, `commit` is the full commit and `commit_tags` its release tags. Each tag has `build`
  (`{"state", "url", "runs"}`): `state` is `building`, `passed`, `failed` or `unknown`, and `url`
  the tag's runs on GitHub. With `?commit=`, `commit_build` is the build of its first tag.
- `POST /api/projects/{id}/deploys` with `{"environment": "production", "commit": "<sha>"}`: queue
  a deploy. `commit` may also be a tag. An empty `commit` deploys the tip of the default branch.
  With `"promote_from": "staging"` instead of `commit`, it promotes what is live there. A deploy
  that needs an approval has the status `awaiting_approval`; a release tag's deploy waiting for
  its release build, `waiting_build`. A blocked one, or an untagged commit
  for an environment that only deploys release tags, gets `409` with the reason. A deploy's `tag`
  is the release tag on its commit, if any. When that release's build is still running or failed,
  it gets `409` with `"code": "release_build"`, the `tag` and its `build` (`{"state", "url",
  "runs"}`), until you add `"build": "wait"` (a running build: the deploy is `waiting_build` until
  it passes) or `"build": "anyway"` (deploy now). A failed build takes only `"anyway"`.
- `POST /api/deploys/{id}/approve`, and `POST /api/deploys/{id}/reject` with `{"note": ""}`:
  decide on a deploy awaiting approval.
- `GET /api/projects/{id}/environments/history`: the settings history, newest first.
- `POST /api/projects/{id}/environments/conflicts` with `{"environments": [...]}`: for each
  environment given (saved or not), the settings that keep its trigger from deploying, as
  `{"conflicts": [[{"field", "message"}], ...]}`. Nothing is saved. `GET
  /api/projects/{id}/environments` has the same in each environment's `trigger_conflicts`.
- `GET /api/deploys/{id}`: one deploy, with its log.
- `DELETE /api/deploys/{id}`: cancel a queued or waiting deploy, or stop a running one.
- `POST /api/deploys/{id}/rollback`: roll back deploy `{id}` to the last good deploy before it.
  `GET /api/projects/{id}/environments` has the rollback each environment allows now in `rollback`
  (`{"of", "to"}`), and `GET /api/deploys/{id}` in `rollback_target`.

The environments are the `environments` field of `PATCH /api/projects/{id}` and of the
`update_project` tool: a list of `{"name", "deploy_command", "build_command", "runs_on", "url",
"health_path", "health_status", "health_timeout", "verify_command", "soak", "auto_rollback",
"deploy_role", "approve_role", "settings_role", "require_tests", "require_live_on", "freezes",
"time_zone", "trigger", "release_tags_only", "wait_for_build", "final_releases_only"}`, which replaces the project's environments. Roles are `member`, `admin` or
`owner` (`approve_role` also `none`). `freezes` is a list of `{"from", "to", "note"}`. `trigger` is
`manual` (the default), `merge` or `release`.

Planners may use the `GET` routes above, without the deploys' logs, except `deploys/live`.
