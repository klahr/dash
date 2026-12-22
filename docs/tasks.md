# Tasks

How a task goes from an idea to a commit on the default branch, and how to control when tasks run.

Tasks run on runners. A member's tasks run only on their own runner or a shared one. If you have
none, add one in **Runners → Add a runner**, or ask an admin for a shared one.

## Add a project

Click **Add project**. With several runners, pick one beside the title. Then pick one of:

- **From GitHub**: your repositories, listed with that runner's `gh`, filterable.
- **New GitHub repository**: pick the **Owner** (you or one of your organizations) and type
  the **Repository name**.
- **From URL**: the runner clones it into its projects folder, or adopts a clone of it already
  there. The dialog shows each step until the clone is done.
- **Local only**: for throwaway work. The runner starts a new repository in its projects folder
  (`git init` and an initial commit), with no remote and no GitHub. Deleting the project deletes
  its folder too.
- **Write a project brief**: Claude interviews you about an idea, writes a brief, and Dash starts
  the project and a goal from it ([Write a project brief](plan-project.md)).

**Agent** is the agent CLI its tasks run on. It starts as Claude Code when a connected runner has
it signed in, else as an agent a runner has ready (see
[Agents](several-computers.md#agents)). A project can also fall back to other agents when no
runner has its agent ready (see
[Fall back to another agent](several-computers.md#fall-back-to-another-agent)).

Repositories already on a runner's disk are added with **Add from this runner…** on its page in
**Runners**. A clone that has a favicon gets it as its project icon.

A *Test command* (e.g. `go test ./...`) is optional but lets Dash check Claude's work. It runs
when Claude finishes, and again in the task's worktree before Dash merges it, unless it already
passed on exactly that code. Claude runs it through Dash (the `run_tests` tool), so tests that
passed in Claude's session aren't run a second time. A task whose tests fail there goes back to
Claude instead of onto the default branch. Make it run what your CI runs (formatting, linters,
tests), so a red build never reaches the default branch. On macOS and Linux, what the Test command
starts in the background (`./server &`) gets `SIGTERM` when it ends, and `SIGKILL` 5 seconds later
if still running.

A run of the Test command that takes more than 20 minutes (40 on Windows, where tests that start
many processes run slower) is stopped and counts as failed. If your
tests take longer, for example on a runner busy with many tasks at once, raise **Project settings →
Commands → Test time limit**. On runners, the hub's setting applies. On macOS and Linux, a run
that hits the limit gets `SIGQUIT` first and is killed 10 seconds later. A hung `go test` then
prints every goroutine's stack, so the task log shows which test hung.

A Test command that exits with status 75 says the machine can't run the tests just now, not that
they fail. Dash then doesn't send the output to Claude, and the merge queue doesn't blame the
task: it waits 10 minutes and tries the merge again. Dash's own `scripts/check.sh` does this when
macOS doesn't start the test programs (`syspolicyd` is down or stuck) and no test failed.

## Add a task

Click **New task** (or press <kbd>n</kbd>) and write what Claude should do, as you would in a
chat; Claude names the task. The sheet's title names the project it goes into, e.g. "New task in
**dash**". <kbd>Shift</kbd>+<kbd>Enter</kbd> starts a new line in the task.
<kbd>Alt</kbd>+<kbd>Enter</kbd> (<kbd>Option</kbd>+<kbd>Enter</kbd> on a Mac) or **Another task** adds a
field for another task.

A project with no tasks yet shows a few example tasks on its board instead of empty columns.
Click one to open **New task** with its text filled in, then edit it and click **Queue**.

Closing the sheet keeps what you typed on this device, and it is back the next time you open it.
Saving the tasks clears it.

Too big for a task? **Something bigger?** has **New goal…** (see [Goals](goals.md)) and **Write a
feature brief** (see [Write a feature brief](plan-project.md#write-a-feature-brief)). What you
typed is carried over.

Type `#tag` to tag the task. Dash takes the tag out of the text and shows it below the field:

```text
Fix login redirect #auth #bug
```

A `#` starts a tag only at the start of a word, and the tag needs a letter. Letters, digits, `-`
and `_` make up a tag, with `.`, `/` or `:` allowed inside it (`#v1.2`, `#scan:deps`). So
`issue #123`, `C#`, `page#top` and `# heading` stay as you typed them, and so does a `#` in
`code`.

**More options…** (or <kbd>Shift</kbd>+<kbd>N</kbd>) opens the full form: the instructions first,
then attachments, a title (empty: Claude names the task), priority, tags, dependencies and the task
it builds on. The model is under **Advanced**. **Something bigger?** is there too.

- **Clear** empties the form and deletes its draft. Click **Undo** in the message that follows to
  get it all back, attachments and tags included.
- **Priority** is **None**, **High** or **Urgent**: urgent tasks start first, then high ones, then
  the rest, oldest first. The API takes the same levels; see [Task priority](mcp.md#task-priority).
  The card shows a priority and a model as chips beside its tags.
- **Split…** has Claude propose smaller tasks for a large one, each reviewed and merged on its
  own. Edit, remove or add to them, then save them all, each one waiting for the tasks it builds
  on. Split from a saved task, the new tasks replace it: tasks that waited for it wait for the
  last new one. Dash asks first when tasks in another project waited for it.

## The board

The board's columns follow a task: *Drafts*, *Queued*, *Running*, *Review*, *Merging* and
*Merged*. On a phone it shows one column at a time; tap a tab or swipe sideways for the next.

- **New task** is at the top right of the board. On a phone it is the **+** button.
- The magnifier at the top searches the cards' titles and instructions as you type.
  <kbd>Esc</kbd> clears it.
- The filters show beside it once there is something to filter: **Mine** and **Tag**, a list of
  the project's tags with a box each.
- The **–** button in a column's head minimizes the column to a thin strip. Click the strip to
  open it again.
- Click a card to open the task in a pane beside the board. The card stays marked; click another
  card to switch. The **×** at the top right of the pane or <kbd>Esc</kbd> closes it. On a phone
  the task opens full screen, with **Back** at the top left.
- **All projects**, at the top of the project switcher, shows every project's tasks on one
  board. See [All projects](all-projects.md).

## Parent tasks

A parent task groups related tasks on the Board. It never runs: it has no worktree, branch, diff
or review, only a title and an optional description.

- The group shows in every column it has tasks in. Each task stays in its own column, under a
  header for the group there. A group with no tasks yet shows in *Drafts*.
- The header shows the group's title and how many of its tasks are in that column, e.g.
  "Auth cleanup · 2 of 5", the worst severity of its tasks, and **⋯**.
- Each group has its own colour: a stripe at the left of its header and the line its tasks hang
  off. It's the same in every column and on every device, so you can see which headers belong
  together.
- Under the title, a thin bar shows the group's tasks by status, in the board's colours: draft,
  queued, running, in review, merging, failed, done. The counts are in words under it, in the
  same order, e.g. "3 drafts, 1 running, 2 done". Click a part of the bar to go to the group's
  header in that status's column.
- Click a header to collapse or expand the group in that column. Dash remembers this per group
  and column on this device. A group starts collapsed in every column.
- Each task under a header works like any task: open, edit, queue, review, delete.
- To queue all the group's drafts, use **⋯ → Queue all**, or press <kbd>s</kbd> on a header.
  Each task then moves on to its own column.
- A search or tag that matches a task in a collapsed group expands it, so the match shows.
- A parent closes by itself once all its tasks are merged or deleted.
- **⋯** on any of the group's headers has **Queue all** (its drafts), **Combine…**
  ([Group & combine](#group--combine) on its drafts), **Rename**, **Add description…**,
  **Ungroup** (its tasks stand on their own, the parent goes) and **Delete all…**. **Delete
  all…** asks whether to delete its tasks too, or only the group.
- On a phone the board shows one column at a time; each column has its own header for the group.
- One level only: a parent can't be inside another parent. A goal's tasks can have a parent too.

Each scan run puts the drafts it adds under a parent of its own, named after the scan and the
day, e.g. "Scan security, Dec 2". See [Scans](scans.md#findings-on-the-board).

### Drag to group

Drag a draft onto the middle of another draft's card to group them. The card you would drop on
is highlighted instead of a gap.

- Onto a draft with no parent: a new parent holds both, named after that draft. Type a new name
  right away and press <kbd>Enter</kbd>, or <kbd>Esc</kbd> to keep it.
- Onto a group's header, or onto a task in a group: the dragged draft joins that group.
- Drop it near the top or bottom edge of a card to move it between cards, as before. Dropped
  among an expanded group's tasks, it joins that group, if the group is in the same project.
- Drag a task out of its group's list, anywhere else in *Drafts*, to take it out. A parent left
  with one task goes, and that task stands on its own. Right below the group's last task is still
  in the group: drop it above the group's header or past the next card, or use **⋯**
  (see [Group without dragging](#group-without-dragging)).
- On a phone, long-press a card to drag it.
- Only drafts group by dragging. Dropping on a card in another column moves the card as usual.

### Group without dragging

Open the draft (<kbd>Space</kbd> on its card) and use **⋯** at its top:

- **Move to group…** lists the project's other open groups. Pick one to move the draft there.
  It shows only when there is such a group.
- **Take out of group** takes the draft out of its group. A parent left with one task goes, and
  that task stands on its own.

In the menus, the arrow keys move and <kbd>Enter</kbd> picks. To make a new group, pick drafts and
use **Keep N groups** in [Group & combine](#group--combine).

## Tags

A task can have tags: short labels such as `backend` or `docs`. They show as chips on the card
and in the task, each in a colour of its own: the same tag has the same colour everywhere, and
severity tags (`critical`, `high`, …) have their severity's colour. Set them under **Tags** in
the task form, or with `#tag` in **New task**; edit them under **Tags** in the task. Type a tag
and press <kbd>Enter</kbd> or a comma to add it; <kbd>Backspace</kbd> in the empty box takes the
last one off. The project's other tags are offered as you type. A task has at most 20 tags, each
at most 40 characters. Click a tag on a card, or tick it under **Tag** above the board, to show
only tasks with that tag. Tick more tags to show tasks with any of them; the list stays open while
you pick. Each tag picked shows as a chip above the board: click it to take it off, or pick
**Clear tags** in the list.

## Drafts from reported problems

Problems that scans find, that Claude reports during a task (`report_issue`), or that are sent to
the API become draft tasks. Each is ready to queue: its prompt holds the title, details, file and
line, suggested fix, severity and type. It gets tags for its type (`bug`, `security`, `issue`),
its severity and its source (`scan:<scan name>` or `reported`).

- A problem a task already has adds no draft. That task's card shows how many times it was
  reported, with its severity, e.g. "low · 3 reports".
- Deleting such a draft deletes it for good. Dash keeps nothing of it: if a scan or Claude
  reports the problem again, it adds a new draft.
- A problem that comes back after its task was merged gets a new draft that names that task.
- A scan run's new drafts are grouped under a parent task of the run (see
  [Parent tasks](#parent-tasks)). **⋮ → Scans…** opens the scans.
- To combine drafts into one, pick two or more and click **Combine**. See [Queue it](#queue-it)
  for how to pick drafts.
- To turn many drafts into a few tasks, use **Group & combine** instead. See
  [Group & combine](#group--combine).

See [Scans](scans.md#findings-on-the-board) for how Dash spots the same problem twice.

## Queue it

Every way of making tasks ends with the same two buttons: **Save draft** (the highlighted one)
keeps it in the *Drafts* column to queue later, **Queue** queues it. In the **New task** sheet,
<kbd>Enter</kbd> saves a draft. In both the sheet and the full form,
<kbd>Ctrl</kbd>+<kbd>Enter</kbd> (<kbd>⌘</kbd>+<kbd>Enter</kbd> on a Mac) queues; in the full
form <kbd>Ctrl</kbd>+<kbd>S</kbd> saves a draft.

To queue a draft from the board, point at its card and click **Queue**. To queue several, tick
the box beside **Queue** on each, or click **Select** at the foot of *Drafts* (on a phone, that is
the way to pick). The bar at the bottom then has **Queue** for the picked drafts, **Select all**,
**Combine** (from two), **Group & combine…** (from three) and **Clear**. <kbd>Esc</kbd> clears it
too.

### Group & combine

**Group & combine** turns many drafts, such as the 40 a scan added, into a few tasks: one per
group of related drafts.

1. Pick the drafts and click **Group & combine…** in the bar. With many drafts, **Group &
   combine all N…** at the foot of *Drafts* picks them all. A scan's run in **⋮ → Scans…** and
   the toast when a scan finishes have it too.
2. Claude sorts the drafts into groups: drafts that touch the same file or area of the code, or
   that need the same kind of fix, about 2 to 6 per group. A draft that fits in no group stays
   on its own. If Claude isn't available (no runner of yours is online, say), Dash groups them
   by scan and folder, then by rule, and says so.
3. Check the groups. Move a draft to another group, to **New group** or to **No group** with the
   menu beside it. Drop a group with its **×**: its drafts stay as they are.
4. Click **Combine N groups**. Each group becomes one task, the most severe draft keeping its
   place. A toast says what the drafts became, e.g. "40 drafts → 10 tasks". Or click **Keep N
   groups** to keep each group's drafts as separate tasks under one
   [parent task](#parent-tasks), named after the group.

Nothing changes before you click one of them, and combining can't be undone.

The task moves to *Queued*, then *Running* as soon as Claude starts on it in its own worktree.
Open the card to follow along. If Claude needs permission for something, Dash asks you.

### When Claude asks a question

Claude can stop to ask you something. The task then shows a question card instead of
**Allow** and **Deny**: each question with its choices, and an **Other** field for an answer
in your own words. Pick an answer for each question and click **Submit**. Claude carries on
with your answers.

Click **Decline** to skip the question. You can tell Claude why. A question nobody answers is
declined like any other request when it times out.

A chat asks its questions the same way: the card shows in the chat, with **Submit** and
**Decline**.

Queue as many tasks as you like: they run in parallel, each in its own worktree.

### Tasks that name the same files

Before a queued task starts, Dash looks for a task in the same project that should go first.
That is a task whose title or prompt names a file this one's names too, and which is ahead of
it in the queue, running, in review or merging. Run side by side, the two would likely conflict
when they merge. So the task waits in *Queued* until that task is merged, and then starts on top
of its code. Its card says which task it waits for, and which file both name.

A file counts when it is written with its folder, such as `web/static/app/todos.js`. A name
with no folder counts only in backticks, such as `README.md`. URLs and absolute paths don't
count.

To run the task anyway, click **Start now** on its card. The two tasks may then conflict, and
Dash sends the conflict back to Claude to fix. Only a task's first run waits like this. A task
sent back with feedback, or with a conflict to fix, already has its branch, so it doesn't wait.

## Review

When Claude is done the task lands in *Review*. Its card shows Claude's summary of what it did
instead of your prompt. Click **Review** on the card (or open it) and
read the diff on the **Changes** tab. The spark button on the card (**Ask Claude**) has Claude
review it first. A changed image
(PNG, JPEG, GIF or WebP) shows as pictures, before and after, here and in **History**. A web
project can also show [before/after screenshots](screenshots.md) of the pages the task changed,
above the diff.

- Not right? Click **Rework…**, say what to change, and it goes back to Claude. When it comes
  back, **Changes** shows what changed since. See [After a rework](#after-a-rework).
- To point at code, comment on its lines. See [Comment on lines](#comment-on-lines).
- To keep your place, mark files viewed. See [Mark files viewed](#mark-files-viewed).
- For a small fix, click **Edit** on a changed file: saving commits your edit on the task's
  branch, so approving merges it with the rest.
- The task's prompt shows folded to its first line. Click **Show** to read all of it.
- **Details**, folded above the tabs, holds the test results and **Token use**: each Claude run
  on the task, with its tokens (and how many were cached), turns and cost. A cost Dash estimated
  from tokens (Codex, or a run stopped early) shows ≈ and "(estimate)". When the tests failed,
  **Details** has a **Tests fail** badge.

### Review tips

The first time you review a task, short tips show one at a time, each beside what it's about:
what **Changes** shows, how to comment on a line, and what **Rework…** and **Approve** do. Click
**Got it** to hide a tip, or **Hide all tips**. They don't come back.

To see them again, open **Account → General** and click **Show review tips again**, or type
`:tips`. Dash keeps which tips you've hidden in this browser, for each user.

### Comment on lines

On the **Changes** tab, click a line of the diff (tap it on a phone) to comment on it. For a range,
shift-click the last line, or tap it before you type. Write what to change and click **Add
comment** (<kbd>Ctrl</kbd>+<kbd>Enter</kbd>).

- The comment shows under its line, with **Edit** and **Delete**.
- Comments are kept with the task until you send them. Closing the task or reloading the page
  keeps them, on every device.
- A bar above the diff counts them. **Discard** throws them all away.
- **Send rework…** (in the bar, or the action bar's **Send rework (n)…**) sends every comment as
  one rework, with an optional note for all of them. Each comment goes to Claude with its file,
  its line numbers and the lines it quotes.
- After you send them, the comments are in the task's history: in the timeline, as that round's
  message to the agent, and under the prompt with the other rework notes.
- A message sent from the task chat in **Rework** mode takes the waiting comments along too.
- When the task has an open pull request on GitHub, each comment is also posted there as you add
  it, and a link **On GitHub** shows under it. See
  [Line comments from Dash](github.md#line-comments-from-dash).

### Mark files viewed

Each file on the **Changes** tab has a **Viewed** checkbox in its header. Check it when you have
read the file: the file folds. Uncheck it to unfold it. Press <kbd>v</kbd> to mark the file in
view (or the one with focus).

- A bar above the files shows how far you are, for example *3 of 7 files viewed*. It fills by
  lines changed, so a big file counts for more than a small one.
- The task's card in *Review* shows the same fill as a thin bar along its bottom edge. Hover it
  for the text. The bar shows once you have viewed a file, and is full when you have viewed them
  all.
- Your marks are kept with the task, for you alone: closing the task or reloading keeps them, on
  every device. Each reviewer sees their own progress, on the card too.
- When a rework changes a file, its mark clears by itself. Files the rework didn't touch stay
  viewed.
- After a rework, when **Changes** shows only what changed since your last review, the bar still
  counts every file of the task's changes.
- A task that changes more than 500 files can't have files marked viewed.

### After a rework

When a task you sent back comes to *Review* again, **Changes** shows only what changed since your
last review. The bar above the diff says so, with the round: **Changes since your last review
(round 2)**.

- The comments you sent with the rework show under their lines, marked **Sent**, so you can check
  each was dealt with. Those whose lines aren't in the new diff are listed in the bar.
- Turn on **Show all changes** for the full diff against the base branch. Dash remembers the
  choice for the task, in this browser.
- When the branch was rebased, or the base branch was merged into it, since your last review,
  the diff since then would mix in other work. Dash then shows the full diff, with a short note
  saying why.
- A task's first review shows the full diff, as before.

Dash records the commit you reviewed each time a task leaves *Review* back to Claude (a rework
or a retry), so every round starts from the one before. A task on a
[runner](several-computers.md) needs Dash updated on that runner too; until then it shows the
full diff, with a note.

## Needs you

**Needs you** in the sidebar (the bottom bar on a phone) lists everything that waits on you,
across all the projects you can see. Its badge counts it, and so does the
number in the browser tab's title. Open it with <kbd>g</kbd> <kbd>i</kbd> or from
<kbd>Ctrl</kbd>+<kbd>k</kbd>.

It lists, oldest first:

- **Review**: tasks in *Review*. A pull request that waits on GitHub, Claude or its checks is
  left out until a person has to act on it, as on the [Wall](wall.md).
- **Question** and **Permission**: Claude asks you something, or asks to run a tool.
- **Failed**: tasks that failed.
- **Deploy**: deploys [awaiting your approval](releases.md#roles-and-approvals). Only the deploys you
  may approve show: you have the environment's **Needs approval from** role, and it isn't your
  own deploy (unless the org has only one admin).

Each row shows the kind, the task or deploy, its project and how long it has waited. The list updates as
items arrive or are dealt with.

Work through it:

1. Press <kbd>j</kbd> and <kbd>k</kbd> to move between rows, and <kbd>Enter</kbd> to open one.
   It opens beside the list (full screen on a phone, with **Back**).
2. Act on it there: **Approve** or **Rework…** a review, **Retry** a failed task, answer a
   question and **Submit**, **Allow** or **Deny** a request (<kbd>y</kbd>, <kbd>A</kbd>,
   <kbd>X</kbd>), or **Approve** or **Reject** a deploy.
3. The next row opens. <kbd>Esc</kbd> closes the pane.

The pane shows the task's prompt, why it failed, its test result and its changes. To comment on
lines or see the timeline, click **Open task** (the arrow at the top): the task opens on its
project's board.

For a deploy, the pane shows its project, environment, release or commit, and who asked for it.
During a freeze, or while a requirement isn't met, it says why **Approve** is refused for now;
you can still **Reject** it. Click **Open on Releases** (the arrow at the top, or the line in
the pane) to open it over its project's pipeline on [Releases](releases.md#the-pipeline).

On a hub, the list covers the hub's projects. Projects on another computer of the hub (which
only platform admins see) aren't in it.

## Approve

Click **Approve**. The task goes through *Merging* and ends up in *Merged*, as one squashed
commit on the default branch, pushed if you like. See [Merge queue](merge-queue.md).

**Approve** on a card waits a few seconds before the merge starts: click **Undo** in the toast to
keep the task in *Review*. In a narrow column the card's **Approve** is a check-mark button.

## Auto-approve

Let low-risk tasks merge on their own instead of waiting in *Review*. Open **Project settings →
Auto-approve** and turn on **Approve tasks automatically**. It is off by default.

A finished task is approved on its own only when all of these hold:

- Its tests passed. The project needs a *Test command*.
- It changed at most **Most changed lines** lines, added plus deleted. Empty means 200.
- Optional: every changed file matches one of **Only these paths changed**, one glob per line.
  `**` matches any number of folders, and a glob with no `/` matches the file name in any folder:

  ```text
  docs/**
  **/*_test.go
  ```

- Optional: **Claude's review found no issues**. Dash then runs the review the **Ask Claude** button
  runs, read-only, as soon as the task finishes, and adds it to the task's chat. The answer must
  start with "Ready to merge". The review runs only when the other rules already hold.

A task is never approved on its own when:

- it had a merge conflict;
- its tests failed, or didn't run;
- it changed `CLAUDE.md`, `.claude/`, `.dash/`, `.github/workflows/`, or the script the test
  command runs (such as `scripts/check.sh`);
- the auto-approve settings changed while it ran.

A task that meets the rules merges as **Approve** does. Its card says **Auto-approved**, its
**Changes** tab lists the rules it met, and the usual *Merged* notification says it was approved
automatically.

A task that misses a rule waits in *Review* as usual. Its card says **Not auto-approved** (hover it
for the reason), and its **Changes** tab and the *Review* notification name the rule it missed.

Auto-approve rules apply when tasks merge in Dash (**Approval & push → Merge it**). With pull
requests, see [Approve tasks automatically](github.md#approve-tasks-automatically). On runners,
the hub's settings apply.

## Move cards

Drag a card to another column to act on it (on a phone, long-press it and drop it on a button
at the bottom). While you drag, each column you can drop on says what the drop does:

- On *Queued*: **Queue** a draft, or **Send back** a task in *Review* for rework.
- On *Drafts*: **Cancel task**. A task with an open pull request has it closed. The toast has
  **Undo** for a few seconds before anything happens.
- On *Merged*: **Approve** (or **Close** a task with no changes), with **Undo** as on the card.
- In the same column: change the order.
- In *Drafts*, onto the middle of another draft: group them. See [Drag to group](#drag-to-group).

When the columns don't fit the window, the board scrolls sideways and its edge is shaded.

In a GitHub project (with pull requests, the default) the review happens on GitHub instead: when
Claude finishes, Dash opens a pull request and the task waits in *Review* with it linked. Reviews
asking for changes go back to Claude. Once it is approved and its checks pass, you merge it, on
GitHub or with **Merge pull request** in Dash (Dash never merges one on its own). See
[GitHub](github.md).

## Tasks with no changes

A task Claude finishes without changing any files (an answer, an investigation) has nothing to
merge. Its card in *Review* says *No changes* and shows Claude's answer. Click **Close** to close
it, or **Ask for changes…** to send Claude a message and have it run again. A closed task is in
*Merged*, marked *Closed · no changes*, with no commit. To skip Review for these tasks, see
[Skip Review for tasks that change no files](boards.md#skip-review-for-tasks-that-change-no-files).

## Follow-up tasks

To continue where a finished task left off, pick it under **Build on** in the full form. The new
task's first run continues that task's Claude session (as a fork; the earlier session stays as it
was), so Claude doesn't explore the code again. The list shows the project's recently merged or
failed tasks.

A task that builds on an unfinished one waits in *Queued* until it is merged or failed.
A task with dependencies waits the same way, and its card says **Waits for** and the task's name.
When that task is still a draft, click **Queue both** on the card. When it failed, the line is red. The
task's detail shows **Builds on #id title**. On a wide screen, change it there under **Build on**
while the task is a draft, queued or failed.

If the earlier session isn't on the computer that runs the task (it ran on another runner, or the
session was deleted), the task starts a fresh session with its full prompt, and its log says so.
On a hub, Dash sends the task to the runner that ran the earlier one when it can.

## Who made a task

The task's pane says who created it ("Created by Ana", or "Created by Dash" for a task Dash made
itself). When your organization has more than one member, each card also shows its creator's
picture or initial, and the filter row above the board has **Mine**: press it to show only the
tasks you created, and again to show everyone's (or type `:mine`). Your browser remembers the
choice. A task whose creator has left the organization, or deleted their account, shows no
creator.

## Limit a project's tasks at once

In **Project settings → Commands**, set **Tasks at once**. At most that many of the project's
tasks run Claude at the same time, on this computer and on its runners together. The others stay
queued, and say why, until one finishes or moves on to its checks. A new project starts at 5. Clear
it for no limit of the project's own. The API field is `max_parallel` (`0` for no limit).

When Claude finishes a task and Dash runs its *Test command*, the task gives up its place, so the
next queued task starts while the tests run. The tests still count toward the computer's own
limit (**Tasks at once** of the runner, or `-parallel`), so a runner never runs more tasks and test
runs together than that. When the tests fail and Claude has a fix left, the task goes back to the
queue ("tests failed; queued to send the output back to Claude"). It waits for a free place like
any other task, then continues in the same worktree and Claude session.

On runners, the tasks spread across them. To cap how many of them one runner takes, set **Tasks
per runner** (see [Shared projects: tasks on runners](several-computers.md#shared-projects-tasks-on-runners)).

To cap what a task, or the project in a day or month, may cost, see [Spending caps](spending.md).

## Weekly pace

The queue pauses when a Claude usage window reaches its limit. To spread the week's usage evenly
instead, turn on **Follow weekly pace** in the usage sheet (click the usage meter). Ahead of the
pace line no new tasks start until the line catches up. Behind it more run at once: one more per
3 hours behind, up to a cap you set (twice the usual by default). Running tasks are never
stopped.

The setting belongs to a Claude account, since runners logged in to the same account share its
limits. The hub groups runners by the account email each reports (the Runners page shows it, with
the plan) and paces each group as one budget, using the freshest usage any of them reported.
Ahead of the line none of them gets new tasks. Behind it, the extra tasks are spread over the
group's runners, up to the boost you pick times their combined usual. The owner of a runner on
the account or an org admin can change it; the hub keeps it in `pace.json`. A runner that doesn't
report an account (an older Dash) is paced on its own, and a runner whose hub doesn't pace (an
older hub) paces itself from its own setting in `usage.json`.

When your runners are on more than one Claude account, the **Claude usage** sheet shows each
account's meters under its email, with the runners on it. Pick the account under **Settings for**
to see and change its pace. The queue shows as paused only when every account waits; while one
still has usage, new tasks go to its runners.

## Start now

While the queue waits for the pace, each queued card says "Waiting for weekly pace", with
**Start now** beside it. To run one task anyway, click **Start now** on its card (or in the task,
or **⋯ → Start now**). It starts as soon as a lane is free; pacing goes on for the other tasks.

**Start now** also runs a task that waits for another to go first (see
[Tasks that name the same files](#tasks-that-name-the-same-files)), and a task that waits for a
runner with the labels it prefers: that run goes to any free runner (see
[Prefer runners with a GPU or more cores](several-computers.md#prefer-runners-with-a-gpu-or-more-cores)).

Only the pace and those waits are skipped: a usage limit, a paused queue, the project's **Tasks at once** and
unmerged dependencies still hold it back. The task's detail says it starts now, and once it runs,
that the run counts toward usage, so the queue may wait a little longer afterwards. Start now is
used up by that run: later runs (a rework, a retry) follow the pace again.

The API is `POST /api/todos/{id}/start-now`. A chat can do it with `queue_todo` and
`start_now: true` (see [MCP](mcp.md#the-chats-task-tools)).

## Pause a project

To hold all of a project's work, choose **⋯ → Pause this project** in the top bar. Its running
tasks stop and go back to *Queued*, paused, keeping their worktree and Claude session; on a hub,
their runners stop them. Its queued tasks are paused too, and no task of the project starts,
including new ones, until you choose **⋯ → Resume this project** (or **Resume project** in the
banner above the board).

Resuming continues each task in its session. A task you paused on its own before stays paused. A
task on a runner that can't be reached keeps running, and Dash says so. The API is
`POST /api/projects/{id}/pause` and `POST /api/projects/{id}/resume`.

## Pause the queue

Platform admins can stop every project's queue at once: choose **⋯ → Pause queue (all
projects)**. No new task starts in any project of this Dash; running tasks finish. It doesn't
stop running work, as **Pause this project** does. Choose **⋯ → Resume queue (all projects)** to
start again. The queue also pauses by itself when a Claude usage window reaches its limit (see
[Weekly pace](#weekly-pace)).
