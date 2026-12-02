# Deploys

Your own scripts do the deploying. Dash runs them on a runner, tells them what they deploy, and
keeps a record of each deploy, so you can see what is live where.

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

## Deploy

Open the project's pipeline on **Releases**: click the project's row on **Releases**, press `gd`, or
choose **Releases →** in **History**. Its **Environments** section has a card for each
environment:

- what is live there, since when, and its version. A deploy of a release tag shows the tag and
  its commit, such as `1.4.0 (a1b2c3d4)`;
- what deploys there on its own: "Deploys each merge to the default branch" or "Deploys each
  release tag";
- how far it is ahead of the others ("staging is 3 commits ahead of production");
- a deploy that is running or queued;
- on a hub, the runners its deploys may run on, and a warning when none of them can.

Press **Deploy…** on a card to pick what to deploy. The picker lists the project's release tags,
newest first. Each shows its commit and how far it is from what the environment runs now, such as
"4 commits ahead of production", "2 commits behind production" or "live on production now". Press
**Deploy** to deploy it.

Each tag also shows its release build: the GitHub Actions runs pushing the tag started.

- **Building**: the runs haven't finished. The picker updates it while it is open.
- **Build passed**: they all passed.
- **Build failed**: one of them failed.
- **No build found**: Dash knows of no runs of the tag (none ran, or the project isn't on GitHub).

Click the state to open the runs on GitHub. This works on a hub and on a single machine: Dash
follows each release tag's build (see [Tag a release](github.md#tag-a-release)).

If you pick a tag whose build failed or is still running, Dash asks first. See
[A release whose build isn't done or failed](#a-release-whose-build-isnt-done-or-failed).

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
   candidate such as `1.4.1-rc.1` (see [Pre-releases](github.md#pre-releases)).
2. Edit the notes. They start from the tasks merged since the last release, as in **Tag
   release…**. The same warnings show: a failed or running build, tasks still running.
3. Check where the tag deploys. A release tag is project-wide: the picker lists every environment
   it deploys to, by name. That is this environment, plus each one set to **Deploys on its own →
   On each release tag**. Production-like environments are called out: those whose deploys need
   an approval, and those named `production` or `prod…`.
4. Press the button. It names the same environments, such as **Tag 1.4.1 · deploys to staging,
   production**. Dash tags the commit, pushes the tag, and deploys it to each of them. The
   environment's build command builds it.

An environment that deploys each release tag on its own gets one deploy of the tag, never two. One
set to deploy final releases only is left out for a pre-release such as `1.4.1-rc.1`, and the
picker says so.

When the tip of the default branch is tagged already, there is no new release to make, and the
picker only lists the tags.

### Promote first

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

Only the org's owners and admins can tag a release. Others who may deploy still see the tags and
**Promote**, with a note on why they can't make a release. Dash checks this on the server too.

With no release tag yet and nothing to tag, the picker offers **Tag release…**, which goes to the
pipeline's **Release** section: it tags the tip of the default branch as origin has it (see
[Tag a release](github.md#tag-a-release)). Release tags are the tags in the project's tag format.
**Tag release…** in **History** still tags any older commit.

**Deploy again** in a deploy's pane deploys that deploy's commit again. When **Deploy…** is greyed
out, the card says why: your role, or a freeze. A requirement the tag doesn't meet refuses the
deploy, with the reason.

### Deploy a commit from History

To deploy a commit that isn't a release, open it in **History** and press **Deploy to…** in its
pane. Pick an environment. An environment you may not deploy to, or one that only deploys release
tags while the commit has none, is listed as unavailable, with the reason. Dash then asks you to
confirm. For a tagged commit it names the tag ("Deploy 1.4.0 (a1b2c3d4) to production?"). For an
untagged one it says so: "a1b2c3d4 isn't tagged; deploy it to production anyway?". This and the
pipeline's **Build** section are the only places in the app to deploy an untagged commit.

### Deploy from a build

The pipeline's **Build** section has a **Deploy…** button on the **Release** block when its build passed, and
on the newest commit on the default branch whose every workflow passed. Press it and pick an
environment. An environment you may not deploy to, or one that is frozen, is greyed out with the
reason. A release opens the **Deploy to <environment>** picker with its tag chosen. An untagged
commit asks you to confirm, as **Deploy to…** in **History** does. If every environment only deploys
release tags, choose **Tag a release first…** instead. Approvals and freezes apply as anywhere else.

**Promote to <environment>** on a card deploys what is live there to the next environment: the
same commit, and the same artifact in `DASH_ARTIFACT`. The build command doesn't run. The next
environment is the one that needs this one's commits live first, else the one below it in
**Project settings → Deploy**. Nothing is promoted from `production`. Have the build or deploy
script report its artifact (see [The script contract](#the-script-contract)), so a promotion
deploys the very same build.

One deploy runs at a time per environment. The others wait in the queue in order.

Below the cards are the deploys, newest first. A deploy opens in a pane over the pipeline (full
screen with **Back** on a phone). Close it with the X, or `Esc`, to go back to the pipeline. Its
address is `/p/<project>/deploys/<id>`. The pane shows:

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

**Stop** stops a running deploy where it runs. **Cancel** takes a queued or waiting one off the
queue.
You may stop or cancel your own deploys, and others' where you may deploy.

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
  the list, and in [**Needs you**](tasks.md#needs-you) of everyone who may approve it. Someone with that role presses **Approve** (it is queued) or **Reject** (it doesn't
  run; they may say why). You can't approve your own deploy, unless the org has only one admin.
- **Who may change settings**: changing or removing an environment needs it. You can't set a role
  above your own.

## Triggers

**Who and when → Deploys on its own** says what deploys to an environment besides someone pressing
**Deploy**:

- **No, only when someone deploys** (the default).
- **On each merge to the default branch**: each task Dash merges, here or as a pull request merged
  on GitHub, deploys its merged commit. While one such deploy still waits to start (queued, or
  awaiting approval), the next merge moves it on to the newer commit instead of queueing another.
- **On each release tag**: each release tagged with **Tag release…**, **Deploy… → New release**
  or `create_release` (see [Tag a release](github.md#tag-a-release)) deploys the tagged commit.
  Pre-release tags such as `1.4.1-rc.1` deploy too, unless the environment takes
  [final releases only](#final-releases-only).

A release tag is a tag in the project's tag format. Set it in **Project settings → Deploy →
Release tags → Tag format**, under the environments (see [Tag format](github.md#tag-format)).

A triggered deploy goes through the same queue, requirements, approvals and freezes as one you
start. One that a freeze or a requirement blocks is recorded as **Failed**, with the reason, so the
list shows it didn't go. Dash records what started it: the merged task, or the tag and who tagged
it.

On a hub, the hub triggers the deploys: it keeps the records. A typical setup deploys `staging` on
each merge and `production` on each release tag, with **Live on first** set to `staging`.

### Settings that keep a trigger from deploying

Some settings together mean the trigger never deploys. Dash still saves them. **Project settings →
Deploy** shows a warning beside the setting as soon as you choose it, and the environment's card on
**Releases** says the same:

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
- `GET /api/projects/{id}/ci/releases?tag=1.4.0`: the release build Dash follows for a tag
  (`state`: `building`, `published`, `failed` or `no_build`, with its `runs`). Without `tag`, the
  latest ones.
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
- `POST /api/projects/{id}/tags` with `{"bump": "patch", "deploy": "staging"}`: tag the tip of the
  default branch (or `"sha"`; `"version"` instead of `"bump"`), push the tag, then deploy it to
  `staging`. You need to be an owner or admin, and allowed to deploy there; a freeze refuses it.
  Both are checked before the tag is made. The answer has the release, the `deploy`, and
  `triggered: true` when the environment's own release trigger made that deploy. If the tag was
  pushed but the deploy was refused (a requirement it doesn't meet), `deploy_error` says why.
- `POST /api/deploys/{id}/approve`, and `POST /api/deploys/{id}/reject` with `{"note": ""}`:
  decide on a deploy awaiting approval.
- `GET /api/releases`: one summary per project you can see, as on the all-projects board.
  `?hide=<id>,<id>` leaves projects out, as the board's **Projects** filter does. A project with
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
