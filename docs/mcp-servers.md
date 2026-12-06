# Connect an MCP server

Connect a remote MCP server (an issue tracker, docs, a design tool) once in Dash, and your tasks
and chats on every runner can use its tools. You sign in to the server in your browser. Dash keeps
the sign-in on the hub: runners never see the server's tokens.

Only remote servers that speak Streamable HTTP are supported. A server that runs as a local
command (stdio) can't be connected yet.

## Connect one

1. Open **Account → MCP servers** (account menu → **Account**).
2. Enter the server's URL, for example `https://mcp.example.com/mcp`, and a name if you want one.
3. Click **Connect** and sign in on the server's page. You come back to **MCP servers**, where it
   shows **Connected**.

Dash registers itself with the server when the server allows it. When it doesn't, Dash shows a
redirect URI: register an OAuth client on the server with that URI, then enter its client ID (and
secret) and click **Connect** again.

The sign-in comes back to the address you use Dash at, so the hub doesn't need to be public.

## Use it

Your next tasks and chats get the server's tools, named `mcp__ext_<name>__<tool>`:

- A task asks you in Dash before it uses one, as for any tool outside the project's allowed tools.
- A chat uses them without asking. In shell mode it asks, as for any tool.

Only your own work gets your servers: a task you created (also on someone else's shared runner) and
your chats. Another member's work never does. A shared runner gets them for your task only while
the task runs on it: once the task is in review, merged or failed, the runner can't reach them.

On someone else's runner, the hub checks each tool call itself. A call goes through only when
you approved that call in Dash (**Allow**) or approved its tool for the task (**Always allow**).
Only you can approve these requests: another member, the runner's owner included, can't, and neither
can the buttons in a notification. **Always allow** there counts for that task only. It doesn't add
the tool to the project's allowed tools. The project's **Always-allowed tools** and the runner's own
allowed tools don't count there: any member can change the project's list, so a runner's owner
can't use your servers without you. If the project allows a `mcp__ext_<name>` tool, a call to it
from your task on someone else's runner is refused without asking, so leave these tools out of the
project's list when your tasks run on shared runners.

## Reconnect or remove

Dash refreshes the sign-in before it expires. When the server refuses that, the server shows
**Needs a new sign-in**: click **Reconnect**. Until then your runs don't get its tools.

**Remove** signs Dash out at the server where it supports that, and deletes the sign-in.

## For admins

- Dash keeps the tokens encrypted with the hub's secret key (`DASH_SECRET_KEY` or
  `<data>/secret.key`). Without one, **Connect** is off.
- Server URLs must be `https`. Dash doesn't call private, loopback or link-local addresses, for the
  server or for the sign-in pages it names. To allow them (a server on your own network, or `http`
  on `localhost` while you develop), start the hub with:

  ```sh
  dash -mcp-private=on
  ```

  or set `DASH_MCP_PRIVATE=on`.
- Connecting, removing, and a failed refresh are in the organization's audit log
  (`mcp.connect`, `mcp.remove`, `mcp.refresh_failed`).
- **Rotate secrets** in incident response clears every MCP sign-in. Everyone reconnects theirs.

## How it works

Each run's MCP config points at Dash on the runner (`/mcp/ext/<id>`), with the run's own token.
The runner passes the call on to the hub (`/runner/mcp/ext/<id>`). The hub checks from its own
records that the run is the server's owner's (for a task, that the task is running on that runner
now, and for a task on someone else's runner, that a person approved the tool call in Dash), adds
the server's token and passes the call on.
Answers, streams included, come back the same way.

Servers you add by hand to `~/.claude.json` on a runner don't load in Dash's chats, which run with
`--strict-mcp-config`, and a task can't sign in to them. Connect them here instead.
