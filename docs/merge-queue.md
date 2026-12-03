# Merge queue

Approved tasks land on the default branch one at a time, through the project's merge queue.
Each project has its own queue, so a long test run in one project never holds up another.

## What happens to an approved task

1. **Sync.** A project that pushes to GitHub first brings its default branch up to date with
   origin.
2. **Merge the default branch in.** Dash merges the default branch into the task's worktree.
   A conflict sends the task back to Claude to resolve. Once fixed, it returns to the queue
   without another review. When the fix leaves nothing to merge, because the default branch
   already has the same change, the task closes: its log says "its changes are already on main
   (from #12 Fix login)". So does a task whose identical change another task merged first.
3. **Test.** The project's **Test command** runs on the result, unless it already passed on
   exactly that code (the same commit, or the same files). Failing tests go back to Claude the same way, so a red build never lands.
   This run can be lighter: see [Short tests at merge](#short-tests-at-merge).
4. **Land.** Dash squashes the branch onto the default branch (one commit per task) and pushes
   it, or, in pull request mode, pushes the branch and opens a pull request (see
   [GitHub](github.md)).

Claude gets a limited number of automatic fixes per task (**Project settings → Commands →
Automatic fix attempts**). When they are used up, the task fails and waits for you to send it
back for rework.

## Where a task is in the queue

The *Merging* column lists its tasks in queue order. The task being merged now comes first, and
its dot pulses. Each card says where its task is:

- **Waiting to merge · 2nd in line, after Fix login**: it waits its turn. Click the task's name to
  open the task ahead of it.
- **Merging · syncing with origin**, **bringing in main**, **running the tests**, or **tested in a
  batch of 3**: the step of the merge running now.
- **Landing on main**: the merge is landing, and pushing when the project pushes.

The task's pane shows the same line. The status menu's **Merge queue** row says how many tasks
wait in this project and which one is merging now.

## Testing several tasks together

When many tasks are approved at once, each one waits for a full test run. A batch tests several
of them in one run instead. It is off by default.

To turn it on, set **Project settings → Approval & push → Test approved tasks** to **Up to N
together** (at most 10). **One at a time** turns it off. The setting shows in "Merge it" mode only: in pull request mode GitHub merges the
work.

A project that runs on runners batches too. Each runner batches the approved tasks it merges.
It builds the batch on top of origin's default branch and pushes the tasks that pass to origin
in one push. If origin moved during the tests, the push is rejected and nothing lands: Dash
brings in origin's new commits, then builds and tests the batch again.

With more than one approved task waiting, Dash:

1. **Picks the batch.** It takes up to that many waiting tasks, in queue order. A task that
   conflicts with the default branch, or with a task already in the batch (checked with
   `git merge-tree`), is left out: it merges on its own later.
2. **Builds it.** In a checkout of its own, Dash puts each task's changes on top of the default
   branch, one squashed commit per task, in order.
3. **Tests it once.** The **Test command** runs on the result.
4. **Lands it.** When the tests pass, the default branch moves to exactly those commits: one per
   task, with the same message as a task merged alone. If the default branch moved while the
   tests ran, nothing lands: Dash builds the batch again on top of it and tests it again.

When the batch's tests fail, Dash tests its tasks one by one, in order, each on top of the
default branch and the tasks before it that passed. Only a task that fails like that goes back
to Claude; the others land. A run that fails once by chance blames no task.

Dash tests one by one rather than splitting the batch in halves: batches are small, so halving
saves few runs, and a task has to fail on its own before it is blamed anyway.

Each task's **Timeline** tab shows its batch: the tasks it was tested with, the test run and how long
it took, and why it landed or went back.

## Short tests at merge

Every task already passed the full **Test command** before review. The merge queue runs it
again on the merged result, in full by default. To make that run lighter, set **Project settings
→ Approval & push → Tests at merge** to **Short**.

With **Short**, Dash sets `DASH_CHECK_SHORT=1` in the environment of the merge queue's test run,
batches included. Nothing else changes:

- The task's own run before review is always full.
- The command decides what to skip. One that doesn't read `DASH_CHECK_SHORT` runs in full.
- A short pass never counts as the full run before review.
- On runners, the hub's setting applies.

Dash's own `scripts/check.sh` reads it. With `DASH_CHECK_SHORT=1` it skips staticcheck and runs
`go test -short`, which skips the end-to-end tests. To run it that way yourself:

```sh
DASH_CHECK_SHORT=1 ./scripts/check.sh
```

The default branch should still get the full suite, for example in CI on every push. A task can
pass the short run and still break a check that only the full run has.

## Conflicts found early

Dash doesn't wait for the merge to find a conflict. For each project, it checks the branches of
the tasks that are running, in review or merging:

- each pair of them, and
- each of them with the default branch.

It merges them with `git merge-tree`, which needs no checkout and changes nothing. Only branches
that changed a file in common are merged, so the check stays cheap. It runs a few seconds after
a task commits or changes state, and about once a minute for changes Dash didn't make (a push to
the default branch, a fetch).

What it finds shows:

- **On the card:** a link marker, "↔ *Fix login*", or "↔ *Fix login* +2" when more tasks are
  linked. Hover it for every conflict and file; click it to open the other task. A conflict with
  the default branch alone shows as "Conflicts with main in auth.go".
- **In the task's detail:** each task (click it to open it) or the default branch it conflicts
  with, and all the files.

The check goes away once the conflict does: a branch changes, or the other task is merged,
fails or is sent back.

When a task gains a conflict with a task ahead of it in the merge queue (one that is merging),
Dash adds a note for Claude naming that task and the files. Claude reads it on its next run of
the task: a test fix, a rework, or when the merge queue sends it back. Each conflict is noted
once.

## Where tasks meet

Dash records each time two tasks meet, on both of them:

- a conflict found between their branches,
- a conflict note one gave the other (the task ahead in the merge queue gives it),
- an `active_work` call of one that listed the other (see [A task's tools](mcp.md#a-tasks-tools)).

These show:

- **On the card**, while the task is queued, running, in review or merging: the "↔" link
  marker above. It is orange while the task has a conflict. Hover it for what happened, for
  example "#12 Fix login also changes auth.go" or "From #12 Fix login, ahead in the merge
  queue: conflicts in auth.go; noted for Claude's next run".
- **In the task's detail:** every meeting, newest first, each with a link to the other task.
- **On the task's Timeline tab**, as marked entries that link to the other task:
  - "📨 From #12, ahead in the merge queue: conflicts in auth.go" when the note is given,
  - "📬 Note from #12 sent to Claude" when the next run gives it to Claude,
  - "👀 Checked other work: #12, #15" when the task calls `active_work`.

A task keeps its 30 latest meetings. A meeting that happens again (another `active_work` call
listing the same task) replaces the earlier one.

A runner reports its tasks' conflicts and meetings to the hub, which shows them on the hub's
board with the hub's task ids. The hub answers `active_work` for its tasks on runners, so it
records those calls itself.

The check needs git 2.38 or newer. With an older git, Dash logs that the check is off and
conflicts are found at merge time, as before.
