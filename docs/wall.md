# Wall view

A read-only, full-screen dashboard of an organization's work for a TV in the office, at
`/wall`. It is laid out for 1920×1080 and scales to fill any landscape screen (16:10, 4:3 and
ultra-wide screens are filled, not letterboxed). Narrow or portrait screens (a laptop window, a
portrait TV, a phone) get a stacked layout that scrolls. Nothing on it needs a click.

From top to bottom:

- **The header**: the overall status, the Claude usage of the 5-hour and 7-day windows (with the
  time left until each resets, e.g. "resets in 3d 4h"), and a clock.
- **The stage bar**: one short row with the flow of tasks, Queued → Running → Review → Merging.
  A pill beside it says when the queue is paused, or runs extra slots to catch up.
- **Running now**: a card per running task (below).
- **Needs a human**: reviews (oldest first), failed tasks and open issues (the tasks made from
  reported problems that are still drafts, waiting for someone to queue them; once queued they show
  in the queue or Running, and in review or failed they get their own row), each with who should act and how long it has waited.
- **Runners**, and **Today**: merges, spend, first-try merges and lines landed, and **Just
  landed**, the last five merges with their time.

Each number is in one place: merges and lines landed are in Today, failed tasks in Needs a human.

## The overall status

The header says in one line how things stand, e.g. "● All good · 5 running" or "▲ Waiting on
people · 5 running · 2 waiting on people", with the reasons below it. Each state has a word and a symbol as well as a colour:

| Status | When |
| --- | --- |
| ● **All good** (green) | Nothing waits on people |
| ▲ **Waiting on people** or **Heads up** (amber) | A review or failed task waits, there are open issues, or a usage window is at 90% or more, or will reach 100% before it resets at the rate it is used |
| ✕ **Needs action** (red) | A review has waited over an hour or a failure over 30 minutes, the queue is paused, or a runner is offline (one last seen in the last 24 hours, or one with tasks only it can take) |

When a row in Needs a human waits too long, the row, the panel's border and its heading turn red,
and the heading says "⚠ waiting too long".

## Running tasks

A card shows the task, its project, the run (only from the second run), lines changed, the
elapsed time and the tool call it is making. When that tool call hasn't changed for 3 minutes,
the line says so: "Stuck on go test ./... for 6m".

A task whose Claude run is done and whose checks (the project's test command) run now has a
**Running checks** chip, and its bar is striped and dimmed. It no longer takes a place in its
project's **Max parallel**, so a project can show more tasks running than its limit. Its
activity line is never flagged as stuck: Claude is done, so a quiet line is expected. The
**Running now** heading says how many run their checks, e.g. "7 (2 checking)", and the Running
stage says "5 working · 2 checking". With `?project=`, for a project with a limit, it says
"5/5 working".

A bar compares the elapsed time with the typical time of the project's earlier runs of the same
kind (first runs, or later runs such as rework): the median of the last 10, as the build and
deploy estimates take it. It reads e.g. "8m / ~12m", turns amber with "over usual" past the
typical time and red with "2× usual" at twice it. A project with no finished runs yet shows the
elapsed time only.

When more tasks run than cards fit (about 5 at 1080p), the list switches to one line per task:
title, bar and time. It switches back once one fewer than that runs, so it doesn't flip on each
poll.

## Usage

When the runners are on more than one Claude account, the wall shows a set of meters per account,
from the newest report of the account's online runners. Signed in, it shows your own runners'
accounts (the org's if you have none), named by email. With a wall link it shows the org's runners' accounts, named by their
runners (in public mode by their aliases, "Runner A"), never by email. An account at its limit is
named in red. The queue shows as paused on limits only when every account that can run tasks is
out of usage.

When a window would reach 100% before it resets at the rate it has been used since the window
began, its meter says so in red ("100% in ~2h at this rate") and the status turns amber: the
queue pauses when it gets there.

## Today

Merges, spend and first-try merges each compare with an average day of the last 7, up to the
same time of day: "▲ Above avg 9", "▼ Below avg 9" or "= Avg 9".

## Updates, stale data and motion

It refreshes every 5 seconds. Changes are animated: a new task's card slides in, a finished
one shows how it ended ("Ready for review", "Failed", "Done") before it leaves, and counts
roll to their new values. Nothing moves while nothing changes. A screen set to reduce motion
gets no animations.

When a refresh fails, or the last good one is older than about two refreshes, the board greys
out, the running timers stop, and a notice in the middle says "Last updated 4 min ago ·
retrying". The next good refresh brings it back.

## Off hours and burn-in

Outside work hours, with nothing running and nothing waiting on people, the wall dims to a
summary of the week ("This week: 84 merged · 91% first try") and the overall status. It comes
back as soon as a task runs or needs a human. Work hours are 08:00 to 18:00, Monday to Friday,
unless the link says otherwise (below).

So an OLED TV doesn't burn in, the whole board moves by a few pixels every 3 minutes.

## Colour and shape

Status is never shown by colour alone: runners are ● online, ☾ paused or on Claude
limits, ↻ updating, or ✕ offline (greyed out), the same marks as on the app's Runners page, in its status
popover and in **Run ▾**; a finished card says ✓ or ✕ and what happened, tests say ✓ or ✗, rows
that wait too long have ⚠, and the overall status has its symbol and word.

## Pull requests under "Needs a human"

In pull request mode a task stays in Review for as long as its pull request is open on
GitHub (see [GitHub](github.md)). The wall lists it under "Needs a human" only while a
person has to act on GitHub, and says what next to `PR #n`:

| The pull request | Listed? |
| --- | --- |
| A draft (its checks still run, or Claude fixes failing ones) | No |
| Changes requested (the review went back to Claude) | No |
| Ready for review, not approved yet | **Awaiting review** |
| Approved (or the project approves automatically), waiting for its checks | No |
| Approved (or the project approves automatically) and green, waiting for a person to merge it (on GitHub, or with **Merge pull request** in Dash) | **Waiting to be merged** |
| A failing check no code change fixes (e.g. an unsigned CLA) | **Blocked on GitHub** |

What a pull request waits for is what Dash last saw while following it; the wall makes no
GitHub calls of its own. Its timer (red after an hour) runs from when the pull request
started waiting for a person, or from when Claude last finished if that is later or wasn't
recorded. Review tasks without a pull request (merge-it mode, or a pull request mode task
whose tests failed before one was opened) are always listed, timed from when Claude
finished.

The Review count in the stage bar is every task in Review; "N on GitHub" says how many of
them wait on GitHub, Claude or their checks rather than a person.

## Opening it

Signed in, open `https://<your dash>/wall`: it shows your active organization, across all
of its projects.

**Organization → Wall view** (account menu → Organization) configures it: pick a **View**, a project, privacy mode and **Hide spend**, open the
wall with them, and (org admins) make and revoke TV links, below. The options are kept in
that browser; they become part of the link.

Options (combine them with `&`):

| Option | Effect |
| --- | --- |
| `?view=<id>` | The wall view to show: `dashboard` (the default) or `dive` ([Dive view](#dive-view)). An unknown id shows the dashboard |
| `?project=<name or id>` | Only that project |
| `?privacy=1` | The public view (below) |
| `?nospend=1` | No costs: the spend in Today and its average. Dash leaves them out of the data, not only off the screen |
| `?hours=8-18` | Dashboard: work hours, for the off-hours summary (`22-6` wraps past midnight; `all` turns the summary off) |
| `?days=1-5` | Dashboard: work days, 0 is Sunday (`1-5` is Monday to Friday) |
| `?token=<wall token>` | Open it without signing in (below) |

`?nospend=1` is for a screen where spend is sensitive. Anyone who can edit the link can remove
it; for a screen outside the organization, use a public wall token.

## A link for a TV

A TV shouldn't keep someone's session. An org admin makes a **wall token** instead: it
opens `/wall` (and its data, `/api/wall`, project icons, `/api/wall/icon`, and members' pictures,
`/api/wall/avatar`) for that organization and nothing else, not the API and not the dashboard. Make one in **Organization → Wall view → Links for TVs**, or with the API:

```sh
# make one (as an org admin, signed in; the secret is shown only now)
curl -b cookies.txt -X POST https://dash.example.com/api/wall/tokens -d '{"name":"Office TV"}'
# → {"token":{"id":3,…},"secret":"dashw_…","path":"/wall?token=dashw_…"}

curl -b cookies.txt https://dash.example.com/api/wall/tokens            # list them
curl -b cookies.txt -X DELETE https://dash.example.com/api/wall/tokens/3 # revoke one
```

Open `https://dash.example.com/wall?token=dashw_…` on the TV. Anyone with the link sees
the wall, so treat it like a password; add `&privacy=1` where visitors walk past.

## The public view

The public view shows only what anyone may see: the overall status, the counts in each stage,
timers and typical times, which tasks run their checks, lines changed, runner slots, Claude usage, merges and the week's summary.
It hides task titles and prompts (in Just landed too), project names (they become "Project A", "Project B"…, lettered by when the
project was made) and icons, runner names ("Runner A"…), why a task failed, why it was sent back
(only "merge conflict" or "failing tests"), activity lines, issue titles, who should act on a
review or failure (names and pictures) and costs. With
it, `?project=` takes a project's id only, so names can't be guessed.

Open it with `?privacy=1`, or make a **public wall token**: its wall is always the public
view, whatever its link says, so it is the one to put on a screen outside the office or
share outside the organization.

```sh
curl -b cookies.txt -X POST https://dash.example.com/api/wall/tokens -d '{"name":"Lobby","public":true}'
```

## What it doesn't show yet

"Spend" is the cost of the Claude runs started today. Tasks from before Dash kept a record of
each run count their whole cost.
"First-try merges" are today's merges that took a single Claude run. Time from queue to
merge isn't recorded, so it isn't shown.
Who should act is a review's author (who created the task) and, for a failed task, who started
its latest run (else who created it). Dash has no assigned reviewers.
Typical run times come from runs Dash timed; until a project has some, they come from the runs
of its tasks in Review or failed.

## Dive view

`/wall?view=dive` shows the board as a calm 3D dive, for a TV that runs all day. Pick **Dive**
under **Organization → Wall view → View**.

![The Dive view](img/wall-dive.jpg)

A dive boat floats at the surface and an old wreck lies on the sand below. Each project is a
place on the wreck (the bow, the cabin, the cargo hold, the mast…) with a light in the project's
colour and its name; past ten projects, the rest are on the sand around it. A project keeps its
place on every reload. Each task is a diver with a stripe in its project's colour:

| Where the diver is | The task |
| --- | --- |
| Sitting on the boat's edge, kitting up | Draft |
| Floating near the surface by the line | Queued |
| Holding on to the line | Blocked |
| At its project's place on the wreck, torch on | Running. The project's label lists them |
| At its project's place, upright, holding up a slate with a ✓ | Running its checks: Claude is done |
| Hanging at the safety stop (5 m) | In review |
| Hanging at the safety stop, at the ladder's end of the bar | Merging |
| Sitting on deck, then fading out | Merged (in the last hour) |
| Floating at the surface with an orange buoy | Failed |

A working diver shows a speech bubble with an icon for what its agent is doing: a pencil
(editing), an eye (reading), a magnifier (searching), a flask (running tests or checks), a gear
(building), a prompt (another shell command), a branch (git), a globe (the web), a thought cloud
(planning) or two people (a helper agent). A diver running its checks shows the flask for as long
as they run. The bubble pops up when this changes and fades after
15 seconds without a tool call. Bubbles move aside, or hide, rather than cover a label or each
other. They show only an icon, so the public view shows them too.

A diver with changes carries a mesh catch bag: its task's diff. The bag grows with the lines
changed, slowly (a log scale) and up to a cap, so a 5-line change and a 5,000-line one both fit.
The items in it are the files changed (up to 8): green for added lines, red for removed ones, in
that share. A task with no diff has no bag. The diver takes the bag down to the wreck, holds it
at the safety stop, and at the top of the ladder drops what is in it into the treasure chest
(below), so on board the bag hangs empty over the boat's rail. Tap a diver to see the counts.
The public view shows the bag too.

A treasure chest at the dive boat's stern fills with today's merges: a piece of gold for each,
up to 32, then a heap of gold that grows more slowly. The newest merges (up to 5) are gems on
top, in their projects' colours. A dashed outline shows how high an average day of the last
week stands by this time of day, so you can see at a glance whether today is ahead or behind.
The label over the chest says both counts, in gold when today is ahead. When a diver climbs the
ladder after its merge, its catch flies into the chest. The public view shows the chest too: it
holds only counts.

Tasks from the same goal, or else under the same parent task, dive as a buddy team. In each
place buddies take neighbouring spots, and in the water a short, slack line joins each buddy to
the next. When buddies are in different places (one working at the wreck, one at the safety
stop), the line parts and only a short stub stays at each diver. A tapped diver's card says how
big its team is. Goals and parents are ids, so the public view groups teams too, without names.

Each runner is a smaller boat on the surface, over the wreck, with its name. It has a light for
each slot (up to 12): lit while a task runs in it, dim while it is free. A paused runner's boat has its anchor
down and flies a yellow flag with a pause sign. An offline runner's boat is dark, its lights off,
tied to a mooring buoy. A thin line runs from each working diver up to the boat of the runner
its task runs on; with more than 8 working divers there are no lines, so the water stays clear.
With more than 3 runners the boats get smaller. Past 8 runners (4 on a phone-sized screen) the last
boat stands for the rest: its label says how many, and its lights are all their slots. The public view shows the
runners as "Runner A", "Runner B"…, as the rest of the wall does.

The weather is Claude usage, from the fullest usage window (the 5-hour or the weekly one). Below
about 60% the sea is calm. Nearer the limit the waves get choppier and clouds drift over the
surface. When a window will run out before it resets, or is full, there is a storm: a dark sky
and a rough sea. With several Claude accounts, the weather is the account with the most room
left, as the queue runs on while any account can. While usage isn't known the sea is calm. The
box at the bottom left says the weather in words. While the queue is paused, the dive boat's
flag flies at half-mast. The public view shows the weather too: it is usage, not spend.

When a task changes state its diver swims there: a backward roll off the boat, down the line to
the wreck, up to the safety stop, up the ladder. A diver coming up from the wreck always stops at
5 m, and stays there until its task is merged. A new task that is queued or already running
rolls off the boat too, and a running one goes down the line to its project. A task that leaves
the board swims out of view.

The box at the bottom left has the organization, the clock, the overall status, the weather and the counts:
divers in the water, working, checking (running their checks), at the safety stop, and back on
board today (today's merges). A project's label says how many of its divers work and how many
check.
Tap or click a diver to see its title, its state and its diff. With a keyboard, press `Tab` to go
from diver to diver and `Esc` to close the card. A screen reader finds the same tasks as a list,
**Tasks in the scene**.

Nothing needs a click. With reduced motion set on the screen, the camera stays still, divers
move without kicking or bobbing, a merged diver's catch goes into the chest without flying there, catch bags, buddy lines and dive lines hang still, the boats don't rock, bags change size at once, the fish and the water stand still, no bubbles rise, and speech
bubbles fade in without popping. The weather shows still: the waves and clouds hold their shape,
and the weather and the flag change at once. In privacy mode
the tags show only what the public view shows. When the data goes stale, the scene dims and
the notice says how old it is.

The screen needs WebGL. Dash serves the 3D library (Three.js) itself, so the TV needs no
internet access, only Dash.

## Write your own wall view

`/wall` is a host for wall views. The host polls `/api/wall`, keeps the server's clock, shows
the "Last updated" notice when the data goes stale, and says when a link doesn't work. A view
only draws. The dashboard above is the view `dashboard`.

A view is an ES module in [`web/static/wallviews`](../web/static/wallviews), named `<id>.js`.
To add one:

1. Put the module (and its stylesheet or images, if any) in `web/static/wallviews/`.
2. Add it to `VIEWS` in [`wallviews/index.js`](../web/static/wallviews/index.js):
   `{ id: "<id>", name: "<name>" }`.
3. Rebuild `dash`. Open `/wall?view=<id>`, or pick it under **Organization → Wall view → View**.

The wall loads only the views listed there, from that folder, never from a URL in the link.
Anyone can load the files in `wallviews/` without signing in (a TV with a wall token loads them
too), so don't put secrets there. There is no way to load a view hosted elsewhere yet.

The module default-exports an object:

```js
export default {
  id: "list",                 // the file name, without .js
  name: "List",               // as Organization → Wall view shows it
  async mount(root, ctx) {},  // once, before the first data; may return a promise
  update(data) {},            // each time /api/wall answers with new data
  tick() {},                  // optional: every second while the page is shown
  stale(info) {},             // optional: the data went stale, or is live again
  unmount() {},               // optional: remove what mount added
};
```

`ctx` has:

| Field | What it is |
| --- | --- |
| `params` | The page's options, a `URLSearchParams`. A view may read options of its own |
| `brand` | This Dash's name |
| `reducedMotion` | `true` when the screen asks for no animations |
| `assetURL(path)` | The URL of a file in `wallviews/`, such as an image |
| `stylesheet(name)` | Loads a stylesheet from `wallviews/` (`"list.css"`). Resolves with its `<link>` once it has loaded; remove it in `unmount` |
| `withToken(url)` | A wall image's URL (`icon`, `avatar` in the data) with the wall's token, which it needs |
| `now()` | The server's time in ms to draw the data at. While the data is stale, the time it was last good |
| `liveNow()` | The server's time in ms, stale or not, for a clock |

`stale(info)` gets `{ stale, lastOk, text }`: whether the data is stale, the server's time of the
last good answer, and the notice's text. While it is stale the page also has the class
`is-stale` on `<html>`, so a view can grey itself out in CSS. The host shows the notice.

The page's palette is CSS variables a view can use: `--bg`, `--panel`, `--raised`, `--line`,
`--text`, `--dim`, `--faint`, and the states `--queue`, `--run`, `--rev`, `--merge`, `--ok`,
`--bad`. `DashPage.el(tag, attrs, ...children)` builds an element; strings become text, never
HTML.

### The data for a view that draws each task

Besides the dashboard's fields, `/api/wall` has:

- `tasks`: one entry per draft, queued, running, review, merging and failed task, and each task
  merged in the last hour. Running ones come first, then review, failed, merging, queued, blocked,
  merged and drafts last; newest first within each.
- `tasks_cut`: how many tasks were left out, if there were more than 200 (drafts and merges go
  first). Missing when none were.
- `projects`: every project the wall shows, with tasks or not, so a view can place each one.

A task:

| Field | What it is |
| --- | --- |
| `id` | The task's id |
| `project`, `project_id` | Its project's name and id |
| `color` | Its project's color (`#rrggbb`), if it has one |
| `state` | `draft`, `queued`, `blocked` (queued, waiting on other tasks), `running`, `review`, `merging`, `merged` or `failed` |
| `since` | When it got to that state (a draft: when it was made; merging: its last change) |
| `title` | Its title |
| `add`, `del` | Lines added and removed |
| `parent` | The parent task it is grouped under on the Board, if any |
| `goal` | The goal that made it, if any |
| `run` | Its run: the one going on while it runs, else its last one |
| `checking` | `true` while it runs and its checks run (Claude is done). `state` stays `running` |

A project has `id`, `name`, `color`, `icon` (a URL for `ctx.withToken`; missing when it has
none), `limit` (its **Max parallel**; missing when it has none), and `working` and `checking`:
its running tasks with Claude at work, and those running their checks, which don't count toward
`limit`. `stages` has the same split for the whole wall (`running`, `working`, `checking`), and
`limit` when the wall shows one project.

The public view applies here too: titles are "Task in Project A", project names are
"Project A"…, and there are no project icons. No entry names a person.

### A minimal view

`web/static/wallviews/list.js`, with `{ id: "list", name: "List" }` added to `VIEWS`:

```js
const h = DashPage.el;
let list = null;

export default {
  id: "list",
  name: "List",
  mount(root) {
    list = h("ul", { style: "font-size:28px;padding:40px;color:var(--text)" });
    root.replaceChildren(list);
  },
  update(data) {
    list.replaceChildren(...data.tasks.map((t) =>
      h("li", { style: `color:${t.color || "var(--text)"}` }, `${t.state}: ${t.title}`)));
  },
  stale(info) {
    list.style.opacity = info.stale ? "0.4" : "";
  },
  unmount() {
    list.remove();
  },
};
