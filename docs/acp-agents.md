# ACP agents and Gemini CLI

A project's tasks can run on an agent CLI that speaks the
[Agent Client Protocol](https://agentclientprotocol.com) (ACP). Dash has one provider for all of
them, with a small profile per agent. The first one is Google's
[Gemini CLI](https://github.com/google-gemini/gemini-cli), as **Gemini CLI**.

Claude Code stays the default. Codex has its own page: [Codex](codex.md). Claude Code can also
run over ACP, to compare the two paths: see [Claude Code over ACP](#claude-code-over-acp).

## Install and sign in

Do this on each computer that runs `dash runner` and should run Gemini tasks.

1. Install the Gemini CLI:

   ```sh
   npm install -g @google/gemini-cli
   ```

2. Run it once and sign in with your Google account:

   ```sh
   gemini
   ```

   Or set an API key in the runner's environment instead. Dash signs in with it when the CLI asks:

   ```sh
   export GEMINI_API_KEY=your-key
   ```

The runner starts `gemini --acp` when it starts, then every hour, and every five minutes to see
whether it is signed in. **Runners** shows each runner's agents, their versions, the features each
reports in its `initialize` answer, and whether they are signed in. A runner gets the `gemini`
label once the Gemini CLI is installed and signed in there.

If its test session fails for another reason than `auth_required`, **Runners** shows
**Sign-in unknown**. The runner keeps its label, but **Add project** doesn't pick the agent for
you. See [Agents](several-computers.md#agents).

The runner finds `gemini` on its `PATH` and in the usual install folders. For a binary elsewhere,
start the runner with `-gemini /path/to/gemini`. Extra
flags for task runs go in `-gemini-args`, for example:

```sh
dash runner -gemini-args "--debug"
```

## Pick Gemini CLI for a project

1. Open **Project settings → Agent & runners**.
2. Choose **Gemini CLI** under **Agent**.

Queued tasks wait for a runner that has the Gemini CLI installed and signed in. To use Gemini CLI
only when no runner has Claude Code ready, pick it under **Then fall back to** instead (see
[Fall back to another agent](several-computers.md#fall-back-to-another-agent)). Scans don't fall
back to an ACP agent: it has no tool rules.

## What works

- **Tasks.** Gemini runs in the task's worktree, in its **Auto Edit** mode: it edits files
  without asking, and asks before commands.
- **Permission prompts.** Each command Gemini asks about shows in **Needs you**, named as Claude
  Code names it (`Bash`, `Edit`, `Read`). **Always** grants work as with Claude Code.
- **Dash's task tools.** `run_tests`, `report_issue` and active work work, and Dash allows them
  without asking.
- **Resume.** After notes or a restart, a task continues its Gemini session.
- **Attachments.** Dash passes their folder with `--include-directories`.
- **The chat.** It reads only: Dash rejects every change Gemini asks to make. It can read the
  code, answer, and create tasks.

## What doesn't

- **Follow-up tasks** start a fresh session with the full prompt. Gemini can't fork a session.
- **Turn limit.** **Turn limit per run** doesn't apply. **Time limit per run** still does.
- **Cost.** Gemini reports tokens, not cost, so Dash shows no cost for its runs, and spending
  caps can't stop them.
- **Models.** A task's model is passed if it isn't a Claude one (`opus`, `claude-…`). Otherwise
  Gemini uses its default model. Effort doesn't apply.
- **Usage limits.** Gemini doesn't report them.
- **Scans.** Scans always run on Claude Code: Dash can't keep an ACP agent's file reads inside
  the scan's checkout.
- **Titles, summaries and splits** use Claude Code or Codex, whichever is signed in. An ACP
  agent can't answer without its tools.

Gemini decides itself which calls it asks about. Reads are never asked about.

## Work for other members

A runner shared with other members runs their tasks on its API key, not its owner's login. Set
`GEMINI_API_KEY` in the runner's environment. Without it, those tasks stop with a message. Such a
task gets a Gemini config folder of its own (`GEMINI_CLI_HOME`).

## Sandbox

A [sandbox](sandbox.md) command (`-claude-sandbox`) wraps `gemini --acp` as it wraps Claude Code
and Codex.

## How it works

Dash starts the agent in the task's worktree and talks JSON-RPC to it on its stdin and stdout
(ACP version 1). It tells the agent that Dash serves no files and no terminals, so the agent
uses its own tools. It opens a session with the worktree and Dash's MCP servers, sends the
prompt, and turns the agent's updates into the task log. Stopping a task sends
`session/cancel`, then ends the agent's processes.

What an agent can do (resume, MCP servers over HTTP) comes from its answer to `initialize`.
The design note is [ACP](acp.md).

## Claude Code over ACP

**Claude Code (ACP)** runs Claude Code through its ACP translator,
[`@agentclientprotocol/claude-agent-acp`](https://www.npmjs.com/package/@agentclientprotocol/claude-agent-acp).
It is there to compare the ACP path with the native one. Use the native **Claude Code** agent
for real work: it does more (see [What doesn't](#what-doesnt-over-acp)).

It is an agent of its own, `claude-acp`, with its own runner label. It never takes tasks meant
for **Claude Code**, and it is never Claude Code's fallback: Dash drops it from a Claude Code
project's **Then fall back to** list, and **Add project** never picks it for you.

### Install and sign in

On each computer that runs `dash runner` and should run it:

1. Install Claude Code and sign in, as for the native agent:

   ```sh
   npm install -g @anthropic-ai/claude-code
   claude
   ```

   Or set `ANTHROPIC_API_KEY` in the runner's environment.

2. Install the translator:

   ```sh
   npm install -g @agentclientprotocol/claude-agent-acp
   ```

The runner starts `claude-agent-acp` to read its version and abilities, and asks
`claude auth status` whether Claude Code is signed in: the translator can't say over ACP.
**Runners** shows the translator's version. A runner gets the `claude-acp` label only when the
translator is installed and Claude Code is signed in (or `ANTHROPIC_API_KEY` is set).

For a binary elsewhere, start the runner with `-claude-acp /path/to/claude-agent-acp`. Extra
flags go in `-claude-acp-args`.

### Pick it for a project

1. Open **Project settings → Agent & runners**.
2. Choose **Claude Code (ACP)** under **Agent**.

To compare, run the same task in a project on **Claude Code** and one on **Claude Code (ACP)**.

### What works

- **Tasks**, in Claude Code's `acceptEdits` mode: it edits files without asking, and asks before
  commands.
- **Permission prompts** in **Needs you**, with Claude Code's own tool names (`Bash`, `Write`),
  so **Always** grants match the native agent's.
- **Dash's task tools**, allowed without asking.
- **Resume and follow-up tasks**, when the translator offers `session/resume`, `session/load` or
  `session/fork`.
- **Models.** Claude model names (`opus`, `claude-…`) are passed as they are.

### What doesn't over ACP

- **Tool rules.** Scans stay on the native agent.
- **Usage limits.** No rate-limit info, so the queue can't pause before a limit.
- **Turn limit.** **Turn limit per run** doesn't apply. **Time limit per run** does.
- **Effort** doesn't apply.
- **Cost** shows only if the translator reports it.
- **Attachments** outside the worktree: the translator has no flag for more folders.
- **Titles, summaries and splits** use the native agent: ACP has no prompt without tools.
- **The chat** only reads.

Work for other members runs on `ANTHROPIC_API_KEY`, without the owner's Claude login, in a
Claude config folder of its own (`CLAUDE_CONFIG_DIR`).

## Add another ACP agent

An agent is a profile in `internal/agent`: a Go value with its start command, its API key
variable, its session modes and its tool names. See `gemini.go`. Register it with
`RegisterACPProfile`, add its `-<name>` flags in `cmd/dash/startup.go`, and its install hint in
`web/static/app/agents.js`.
