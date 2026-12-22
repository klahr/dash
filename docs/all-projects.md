# All projects

One board with the tasks of every project you can see, so you don't have to switch between
projects. Its columns are the usual ones: a single **Review** column holds every project's
reviews.

## Open it

- Click **All projects** at the top of the project switcher (the top bar's project name, or the
  sidebar's project list; on a phone, the menu).
- Or open `/all`, for example `https://dash.example.com/all`. A task open on it has its own link,
  `/all/tasks/<id>`. A reload or a shared link opens the same place.

Pick a project in the switcher to go back to its own board. Goals, History and Code are one
project's: they open the project of the open task, else the last project you had open.

## Tell the projects apart

Each card has:

- a stripe down its left edge in its project's color,
- a small line above its title with the project's icon and name.

Two projects can have similar colors, so the card names the project too. In **Group by project**
the card leaves that line off: the row's head names the project. Set a project's color and icon in
**Project settings → General** (see [Project color](project-color.md)).

## Show and hide projects

Click **Projects** in the board's filters. It lists each project with its icon, name and number
of tasks, and a box that is ticked while the project shows.

- Tick or untick a box to show or hide that project's tasks. The list stays open, so you can pick
  several.
- **Show all** shows every project again.
- The button names the project when only one shows, or says how many show, such as
  **2 of 5 projects**.

This browser keeps your choice.

## Group by project

Click **Group by project** in the board's header (on a phone, the icon beside search) to give each
project a row of its own, headed by its icon, name and color. Each row has the usual columns, and
**+** in its head adds a task to that project. Click it again to mix the tasks together. This
browser keeps your choice.

Click a row's head to collapse the row, and again to open it. A collapsed row shows only its head,
which counts the project's tasks in each column, such as **Drafts 2 · Queued 3 · Review 1**. The
counts stay live. With the keyboard, <kbd>Tab</kbd> to the head and press <kbd>Enter</kbd> or
<kbd>Space</kbd>. This browser remembers which rows are collapsed. A card can't be dropped on a
collapsed row: open it first.

## Act on a card

Approve, Ask for changes, Queue, Retry, Stop, Preview and the task's pane act in the card's own
project, with that project's settings and your rights in it. Live updates arrive for every project
on the board, hidden ones included.

## Search

Press `/` to search the tasks of every project, or `Ctrl-k` to search projects and commands too.
Each task found names its project.

## New task

**New task** (<kbd>n</kbd>) has a **Project** field. It starts on:

1. the only project shown, when **Projects** hides all the others;
2. else the project of the open task;
3. else the project the open chat pane shows (not **General** or a goal's chat);
4. else the project you last added a task to from this board.

**+** in a project's row (Group by project) picks that project.

Text you typed but didn't save comes back with the project you picked for it. If that project is
gone, pick another one before you save. **+** in a project's row still picks its own project.

## Project settings

A project's settings open on that project's own board:

- Open the ⋮ menu in the top bar, click **Project settings…** and pick the project.
- Or, in **Group by project**, click the settings button in the project's row head.

## Chat

A project chat runs in one project's checkout. On this board:

- with a task open, the chat is in that task's project, and says so above the messages;
- with no task open, pick the project under **Chatting in**.

## Queue order

The queue is one order across projects: when a runner is free, Dash starts the first queued task
that may start, of any project. So:

- In the mixed view, drag a queued card above or below any other card to change its place.
- In **Group by project**, a row is one project's. Drag a card within its own row. A card dropped
  in another project's row goes back, with a note: a task stays in its project.

## What it shows

- The projects you can see in the organization you work in. Another organization's tasks are
  never on it.
- Merged tasks of the last 7 days, at most the newest 100; those older than a day show under
  **Show older merged tasks**. Older ones are on each project's own board.
- Of each project, the newest 50 drafts and the newest 50 failed tasks. A note under the board
  counts the rest, which are on each project's own board.
- Drafts' **Select**, **Group** and **Delete merged…** are on each project's own board.

The board is read in one request per computer (this Dash, and each runner with projects of its
own), not one per project.
