import { $, dateText, h } from "./dom.js";
import { api } from "./api.js";
import { ask, attempt, busy, toast } from "./dialogs.js";
import { agoText } from "../time.js";
import { accountSection } from "./accountsheet.js";

// ------------------------------------------------------------------ MCP servers
// Account → MCP servers: remote MCP servers the user signs in to with OAuth.
// The hub keeps their tokens and passes their tasks' and chats' calls on
// (internal/mcpext); here they connect, reconnect and remove them. Signing
// in leaves the page for the server's sign-in, which comes back to the hub
// and then to this section.
accountSection("mcp", loadMCP);

const STATUS = {
  connected: ["Connected", ""],
  pending: ["Sign-in not finished", "warn"],
  signin: ["Needs a new sign-in", "err"],
};

async function loadMCP() {
  const res = await api("GET", "/api/account/mcp-servers", null, "");
  const off = !res.available;
  $("#mcp-connect-form").hidden = off;
  $("#mcp-off").hidden = !off;
  if (off) $("#mcp-off").textContent = "This Dash can't connect MCP servers: it has no secret key to keep their sign-ins encrypted with.";
  const rows = (res.servers || []).map(row);
  $("#mcp-list").replaceChildren(...(rows.length ? rows : [h("li", { class: "hint" }, "No MCP servers connected yet.")]));
}

function detail(s) {
  const parts = [new URL(s.url).host];
  if (s.status === "connected") parts.push(`connected ${agoText(s.updated)}`);
  else parts.push(`added ${dateText(s.created)}`);
  return parts.join(" · ");
}

function row(s) {
  const [label, tone] = STATUS[s.status] || [s.status, ""];
  return h("li", { class: "item-row mcp-row" },
    h("span", { class: "runner-name" }, s.name),
    h("span", { class: `mcp-status${tone ? ` tone-${tone}` : ""}` }, label),
    h("span", { class: "item-sub hint" }, detail(s)),
    s.status !== "connected" || s.error
      ? h("button", { class: "btn small", type: "button", onclick: attempt((e) => busy(e.currentTarget, () => reconnect(s))) }, "Reconnect")
      : null,
    h("button", { class: "btn small danger", type: "button", onclick: attempt(() => remove(s)) }, "Remove…"),
    s.error ? h("p", { class: "hint err-text mcp-error" }, s.error) : null);
}

// signIn goes to the server's sign-in, or reloads the list when there is none.
async function signIn(to) {
  if (to) { location.assign(to); return; }
  toast("Connected");
  await loadMCP();
}

async function reconnect(s) {
  const res = await api("POST", `/api/account/mcp-servers/${s.id}/reconnect`, null, "");
  await signIn(res.authorize_url);
}

async function remove(s) {
  if (!await ask({ title: `Remove ${s.name}?`, body: "Its sign-in is revoked where the server allows it, and your tasks and chats stop getting its tools.", ok: "Remove", danger: true })) return;
  await api("DELETE", `/api/account/mcp-servers/${s.id}`, null, "");
  toast(`${s.name} removed`);
  await loadMCP();
}

async function connect() {
  const url = $("#mcp-url").value.trim();
  if (!url) { $("#mcp-url").focus(); throw new Error("Enter the server's URL."); }
  const body = { url, name: $("#mcp-name").value.trim() };
  if (!$("#mcp-client").hidden) {
    body.client_id = $("#mcp-client-id").value.trim();
    body.client_secret = $("#mcp-client-secret").value;
    if (!body.client_id) { $("#mcp-client-id").focus(); throw new Error("Enter the client ID you registered."); }
  }
  let res;
  try {
    res = await api("POST", "/api/account/mcp-servers", body, "");
  } catch (e) {
    if (e.data?.code !== "needs_client") throw e;
    // No dynamic registration: the user registers Dash there and gives its client.
    $("#mcp-client-hint").replaceChildren(
      "This server doesn't let Dash register itself. Register an OAuth client there with this redirect URI, then enter its client ID (and secret) and connect again: ",
      h("code", {}, e.data.redirect_uri));
    $("#mcp-client").hidden = false;
    $("#mcp-client-id").focus();
    return;
  }
  $("#mcp-url").value = $("#mcp-name").value = $("#mcp-client-id").value = $("#mcp-client-secret").value = "";
  $("#mcp-client").hidden = true;
  await signIn(res.authorize_url);
}

$("#mcp-connect").addEventListener("click", attempt((e) => busy(e.currentTarget, connect)));
$("#mcp-url").addEventListener("keydown", (e) => { if (e.key === "Enter") { e.preventDefault(); $("#mcp-connect").click(); } });
// A client id belongs to the URL it was asked for.
$("#mcp-url").addEventListener("input", () => { $("#mcp-client").hidden = true; });
