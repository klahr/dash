# Contributing to Dash

Thanks for helping. Bug reports, fixes, docs and features are all welcome. For anything bigger
than a small fix, open an issue first so we can agree on the approach before you write it.

## Contributor License Agreement

Every contribution needs a signed [Contributor License Agreement](CLA.md). You keep the
copyright in your work; the CLA gives the project owner a license to use it, including under
licenses other than AGPL-3.0 (Dash is AGPL-3.0 today, and a paid hosted version is planned).

You sign once, on your first pull request: the CLA assistant comments on it, and you reply with

```
I have read the CLA Document and I hereby sign the CLA
```

Your signature is recorded in the repository and covers your later pull requests too. A pull
request can't be merged until everyone who committed to it has signed. If the check doesn't
update, comment `recheck`.

## Build

You need git and Go (the version in [`go.mod`](go.mod)). Node is not needed to build.

```sh
cp .env.example .env          # set DASH_USERNAME and DASH_PASSWORD
go build -o bin/dash ./cmd/dash
go build -o bin/dash-mcp ./cmd/dash-mcp
./bin/dash
```

Then open <http://127.0.0.1:7788>. See the [README](README.md) for the rest of the setup.

The web client in [`web/static`](web/static) is plain JavaScript modules, embedded in the
binary; rebuild `dash` to see your changes. CodeMirror and xterm.js come
from [`web/editor-bundle`](web/editor-bundle) and are committed; only rebuild them
(`npm ci && npm run build` there) when you change `entry.js` or its dependencies.

## Test

Run what [CI](.github/workflows/ci.yml) runs before you open a pull request:

```sh
gofmt -l .                                  # must print nothing
go mod tidy && git diff --exit-code go.mod go.sum
go vet ./...
go build ./...
go test -race ./...
for f in web/static/*.js web/static/app/*.js web/static/wallviews/*.js; do node --check "$f"; done
node --test web/*_test.mjs                  # also run by go test, when node is installed
```

`node --check` only checks syntax. [`web/importcheck_test.mjs`](web/importcheck_test.mjs), one of
the Node tests, checks names: every name a script in `web/static`, `web/static/app` or `web/static/wallviews` uses must be
declared in it, imported, or a browser or JavaScript global, and every name it imports must be
exported by that module. When it flags a real browser global, add the name to `BROWSER_GLOBALS`
in that file.

[`scripts/check.sh`](scripts/check.sh) runs gofmt, vet, staticcheck, the tests and
`node --check` in one go. When you develop Dash with Dash, set it as the project's **Test
command**: Dash then runs it in each task's worktree before merging, and sends a red build back
to the task.

```sh
./scripts/check.sh
```

It gives each test package 15 minutes (30 on Windows), less than Dash's default **Test time
limit**, so a hung test fails with every goroutine's stack and its name in the summary. If you
raise the project's **Test time limit**, you can raise this one too with `DASH_TEST_TIMEOUT`:

```sh
DASH_TEST_TIMEOUT=25m ./scripts/check.sh
```

When the test setup itself fails in a task (a timeout, a flaky or slow test), the task reports it
rather than changing `scripts/check.sh`; see
[CLAUDE.md](CLAUDE.md#when-the-test-setup-fails).

On macOS, Gatekeeper (`syspolicyd`) checks every newly built test binary before it starts, with a
request to Apple's notarization service, and keeps scanning it after it starts. It crashes when a
binary it is scanning is deleted, so `scripts/check.sh` keeps the test binaries until it ends.
`syspolicyd` checks one binary at a time, so `scripts/check.sh` starts the test binaries one at a
time too ([`scripts/exec-gate.sh`](scripts/exec-gate.sh)): each waits only for its own check, not
behind the others. The tests still run side by side once started. On macOS this turns off go
test's cache.

When `syspolicyd` crashes, or those requests time out, the binaries it was checking don't start.
`scripts/check.sh` kills a test binary that is still waiting to start after 2 minutes, prints
`never started (stuck at exec …)`, waits (up to 5 minutes) until a new program starts again, and
runs those packages again, linked so that each binary is a new file to `syspolicyd`. It repeats
this while binaries are held and there is time. The `dash` and `claude` that the tests in
[`cmd/dash`](cmd/dash) build get 4 minutes, and then that package runs again too. When another test
failed as well, nothing runs again.

When every test binary waits like that, killing them one at a time takes longer than the
**Test time limit**. So 16 minutes after `scripts/check.sh` started, while binaries still wait to
start, it stops `go test`, doesn't run them again, and fails with `macOS still holds test binaries
at exec`. It exits with status 75 (see below) unless a test or another package failed before that.
If you raise the project's **Test time limit**, raise this one too with
`DASH_TEST_DEADLINE`, to 4 minutes less:

```sh
DASH_TEST_DEADLINE=35m ./scripts/check.sh
```

The lasting fix is to exempt the runner from the check (Developer Tools, below).

Sometimes no new program starts at all, not even `go build` of a hello-world, while installed
ones (bash, node) run as before. The tests are not at fault then: the Mac's code-signing check is
stuck. `SecurityAgent` uses CPU, and the log repeats `taskgated` errors such as `MacOS error:
-67062`. Look at the Mac's screen for a security or password prompt and answer it. If programs
still don't start, restart the Mac, then run the checks again.

After each crash, launchd waits longer before it starts `syspolicyd` again: up to 20 minutes once
it has crashed many times in a row. Until then no new program starts on the Mac, not even a signed
one. `scripts/check.sh` then prints `macOS's syspolicyd isn't running`, kills a test binary that
is waiting to start after 40 seconds rather than 2 minutes, and fails rather than running those
packages again. When those are its only failures, it exits with status 75, as it does when there is
no time left to run held packages again: Dash then tries the merge again later instead of sending
the task back. See how often it has crashed since the Mac started:

```sh
launchctl print system/com.apple.security.syspolicy | grep -E 'state|crashes|minimum runtime'
```

Restarting the Mac resets the wait. The check runs one binary
at a time for the whole machine, and the wait counts against go test's timeout, so with several
worktrees testing at once even a tiny package can take minutes. On macOS `scripts/check.sh`
therefore runs half as many packages at once as there are CPUs. Change that with
`DASH_TEST_PARALLEL`:

```sh
DASH_TEST_PARALLEL=4 ./scripts/check.sh
```

To skip that check for the tests, add the program that runs `scripts/check.sh` to **System
Settings → Privacy & Security → Developer Tools**, and turn it on. The programs it starts (go,
its test binaries) then start without waiting for `syspolicyd`. In a terminal, add the terminal
app (Terminal, iTerm). On a Dash runner, add its `dash` binary, the first path in its LaunchAgent:

```sh
plutil -extract ProgramArguments.0 raw ~/Library/LaunchAgents/com.github.klahr.dash-runner.plist
```

In the file dialog, press `⌘⇧G` and paste that path. Then restart the runner, or the terminal. If
**Developer Tools** isn't listed, run this once to make it show:

```sh
sudo spctl developer-mode enable-terminal
```

The setting holds for that exact binary: after the runner updates itself, check it again.
When `scripts/check.sh` fails after killing a test binary that never started, it prints a reminder.

To avoid the wait, exempt
the app that runs your tests: add it under **System Settings → Privacy & Security → Developer
Tools**. If Terminal isn't listed there, run this once:

```sh
sudo spctl developer-mode enable-terminal
```

The same check runs on every new script a test executes. For a fake `gh`, `git` or `claude`, use
`testbin.Write` from [`internal/testbin`](internal/testbin): it links the stand-in to one shared
launcher, so macOS checks that launcher once rather than every script.

For a quick loop while you work, `go test -short ./...` skips the end-to-end tests in
[`cmd/dash`](cmd/dash) (the `TestHub…` and `TestBrowser…` tests, which build dash and run a
real hub and runner), and the slowest end-to-end tests in [`internal/queue`](internal/queue) and
[`internal/api`](internal/api) (they call `slow(t)`: batches, conflict chains, hub and runner
fleets). Run the full suite, without `-short`, before you open a pull request; CI
always does.

A package whose tests run git calls `testgit.Run` from its `TestMain`
([`internal/testgit`](internal/testgit)): git then ignores your global and system config and
inherited `GIT_DIR`-style variables, and can't find the checkout the tests run in. Give every git
a test starts a folder of its own (`cmd.Dir`, or `-C`), never the package's.

A package whose tests open stores calls `store.UseMigratedTemplateInTests()` from its `TestMain`:
every new database is then copied from one migrated once per test binary, instead of running
all the migrations again (slow under `-race`). An existing database is still migrated for real.
Tests of a migration build the older schema themselves, so they aren't affected.

A package whose tests make many repositories calls `gitops.UseRepoTemplateInTests()` from its
`TestMain`: `InitRepo` into a new, empty folder then copies a repository seeded once per test
binary, instead of starting eight git processes, which is slow on Windows. A folder with files
in it is still seeded with git.

Tests live next to the code they test (`foo.go` and `foo_test.go`) and use the standard
`testing` package. They must not depend on your own setup: no network, no real Claude, no
GitHub. Tests that run git create throwaway repositories in `t.TempDir()`; see
[`internal/queue/main_test.go`](internal/queue/main_test.go) for how they keep your git config
(such as commit signing) out of the way. For UI changes, also try them in the browser, and on a
narrow phone-sized window.

[`cmd/dash/browser_test.go`](cmd/dash/browser_test.go) clicks through the web client's main
flows (sign in, new task, review, rework with comments, approve and merge, drag and drop,
permission approval) in headless Chrome, against a real hub and runner with
[`testdata/fakeclaude`](cmd/dash/testdata/fakeclaude/main.go) for Claude Code. It uses the
Chrome or Chromium (108 or later) on your `PATH`, or `DASH_TEST_CHROME=/path/to/chrome`, and is skipped
without one, or when it can't start for a missing system library (CI sets `DASH_TEST_BROWSER=require` so it can't be skipped there). Run it alone
with `go test -run TestBrowserMainFlows -v ./cmd/dash`; when a step fails it logs the page's
text and saves a screenshot.

On a Mac, Chrome in `/Applications` is used only when you pick tests with `-run`: a full
`go test ./...` skips the browser tests. Run them yourself after a change to the web client:

```sh
go test -run Browser ./cmd/dash
```

On a Mac, `scripts/check.sh` runs the browser tests last, by themselves, for one checkout at a time.
They take about 7 minutes. No browser test starts later than 16 minutes after the script did
(`DASH_TEST_DEADLINE`), so on a busy Mac some or all are left out. The script then still passes, and
says at the end how many did not run. When up to 5 browser tests fail, it runs those once more, one
at a time, and names the ones that then pass as flaky. To give them more time, raise the project's **Test time
limit**, and set `DASH_TEST_DEADLINE` 4 minutes below it. To leave them out:

```sh
DASH_TEST_BROWSER=off ./scripts/check.sh
```

The browser tests run half as many at once as there are CPUs (a quarter on macOS); set
`DASH_TEST_BROWSERS=2` to run fewer. Their waits stretch with the load average (on Linux and macOS, up to 4 times). On a busy
Windows machine, stretch them yourself, for example 3 times:

```sh
DASH_TEST_SLOW=3 go test ./cmd/dash
```

When a test needs a deadline for something that starts processes, use `testload.Slow(d)`
([`internal/testload`](internal/testload)), which stretches it the same way.

## Code style

- **Go:** `gofmt`, and `go vet` clean. Standard library first; add a dependency only when it
  clearly pays for itself, and keep `go.mod` tidy. Builds are static (CGO off), so no cgo
  dependencies (SQLite is `modernc.org/sqlite`).
- **JavaScript:** plain ES modules in `web/static`, no framework and no build step. Keep it
  working without a bundler.
- **Comments** say why, not what: the reason for a choice, a constraint, or a trap, in full
  sentences. Every package and non-obvious function has one.
- **Small and direct.** Prefer the simplest code that works over abstractions for later. Match
  the style of the code around you.
- **Docs** in [`docs`](docs) and the README are short and plain: say what to do, with commands
  that can be copied. Update them in the same pull request when you change behaviour, flags or
  setup.
- **Security:** Dash runs commands on people's computers. Treat anything from the network as
  untrusted, keep data scoped to its organization, and don't log secrets.

## Pull requests

1. Fork the repository and branch from `main`.
2. Keep each pull request to one change. Unrelated fixes go in their own pull request.
3. Add or update tests and docs for what you change.
4. Make sure the checks above pass.
5. Write a short title that says what the change does, as in the existing history (for
   example "TOTP two-factor login" or "Org scoping of all data and live state"), and say in the
   description why, and how you tested it.
6. Sign the [CLA](CLA.md) when the assistant asks.

Pull requests are squashed into one commit on `main` when they're merged.

## Reporting security issues

Please don't open a public issue for a vulnerability. Use GitHub's
[private vulnerability reporting](https://github.com/klahr/dash/security/advisories/new)
instead.

## For maintainers

The [CLA workflow](.github/workflows/cla.yml) stores signatures in `signatures/cla.json` on the
`cla-signatures` branch, so signing never needs a commit on a protected `main`. Create that
branch once before the first outside pull request:

```sh
git push origin main:cla-signatures
```

The repository owner and bot accounts (`*[bot]`) are exempt.

CI runs the checks in parallel jobs: **Lint** (gofmt, tidy, vet, staticcheck, govulncheck,
`npm audit` in `web/editor-bundle` and `scripts/tutorials`, the build and `node --check`) and three test jobs, **Test (internal/api)**, **Test (cmd/dash)** with
the browser tests, and **Test (other)** for every other package. The **Go** job passes only when
all four did, so branch protection requires that one check rather than each job. When you give
another package a test job of its own, add it to the matrix and to the `go list` that the
**Test (other)** job leaves out.

`main` is protected: a pull request can't be merged until the CI checks (`Go`,
`GoReleaser config`, `Docker image`) and the `CLA` check pass, and `main` can't be force-pushed
or deleted. Admins aren't held to it, so the owner can still push to `main` directly. To set
it up again (on a fork, say):

```sh
gh api -X PUT repos/OWNER/REPO/branches/main/protection --input - <<'EOF'
{
  "required_status_checks": {
    "strict": false,
    "checks": [
      {"context": "Go", "app_id": 15368},
      {"context": "GoReleaser config", "app_id": 15368},
      {"context": "Docker image", "app_id": 15368},
      {"context": "CLA", "app_id": 15368}
    ]
  },
  "enforce_admins": false,
  "required_pull_request_reviews": null,
  "restrictions": null,
  "allow_force_pushes": false,
  "allow_deletions": false
}
EOF
```

`app_id` 15368 is GitHub Actions, so only Actions can report these checks. If you rename a
job in `ci.yml` or `cla.yml`, update the required checks to match, or every pull request will
wait forever for a check that never comes.
