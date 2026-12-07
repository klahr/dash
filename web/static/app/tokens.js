import { $, dateText, h } from "./dom.js";
import { api } from "./api.js";
import { ask, attempt, toast } from "./dialogs.js";
import { state } from "./state.js";
import { refreshMachines } from "./events.js";
import { copyBlock } from "./prefs.js";
import { askPassword } from "./myaccount.js";
import { agoText } from "../time.js";
import { accountSection } from "./accountsheet.js";

// ------------------------------------------------------------------ tokens & connected apps
// Everything that signs in as the user without a browser session: API
// tokens and OAuth clients (claude.ai connectors) they allowed, in Account →
// Apps & tokens, and runners they registered, in Runners' overview. Each is
// pinned to one org.
accountSection("tokens", loadTokens);
async function loadTokens() {
  // A new token's secret stays until the sheet closes (below), not until
  // this section loads again: glancing at another section mustn't lose it.
  const orgs = state.me?.orgs || [];
  $("#token-org").replaceChildren(...orgs.map((o) => h("option", { value: o.id, selected: o.id === state.me?.org?.id }, o.name)));
  $("#token-org").hidden = orgs.length < 2;
  await renderTokens();
}

// tokenDetail is a token's line under its name: lead (by default its org),
// what it may do, when it was last used, and when it was made or, for a
// connected app, when its sign-in ends.
export function tokenDetail(t, lead = [t.org.name]) {
  const parts = [...lead];
  if (t.kind !== "runner") parts.push(t.scopes.includes("write") ? "read and write" : "read only");
  parts.push(t.last_used ? `used ${agoText(t.last_used)}` : "never used");
  if (t.kind === "oauth" && t.expires) parts.push(`signed in until ${dateText(t.expires)} unless used`);
  else parts.push(`created ${dateText(t.created)}`);
  return parts.join(" · ");
}

// What revoking a token of each kind does, as Revoke…'s confirmation says.
const REVOKE_BODY = {
  oauth: "The app is signed out at once and has to be connected again to use Dash.",
  runner: "The runner is disconnected now and its token stops working. Register it again with a new code to bring it back.",
  api: "Anything using this token loses access at once.",
};

// tokenRow is a token's row in a list: its name (and an API token's prefix),
// tokenDetail with lead, and a Revoke… button that asks (title) and then runs
// revoke. No button without revoke.
export function tokenRow(t, { lead, title = `Revoke ${t.name}?`, revoke } = {}) {
  return h("li", { class: "item-row" },
    h("span", { class: "runner-name" }, t.name, t.kind === "api" ? h("code", { class: "hint" }, ` ${t.prefix}…`) : null),
    h("span", { class: "item-sub hint" }, tokenDetail(t, lead)),
    revoke ? h("button", { class: "btn small danger", type: "button", onclick: attempt(async () => {
      if (!await ask({ title, body: REVOKE_BODY[t.kind], ok: "Revoke", danger: true })) return;
      await revoke();
    }) }, "Revoke…") : null);
}

// renderTokens draws the lists of kinds ("api", "oauth", "runner") from a fresh list.
async function renderTokens(kinds = ["api", "oauth"]) {
  const list = await api("GET", "/api/tokens", null, "");
  const row = (t) => tokenRow(t, { revoke: async () => {
    await api("DELETE", `/api/tokens/${t.id}`, null, "");
    toast(`${t.name} revoked`);
    await renderTokens([t.kind]);
    if (t.kind === "runner") await refreshMachines();
  } });
  const of = (kind, empty) => {
    const rows = list.filter((t) => t.kind === kind).map(row);
    return rows.length ? rows : empty ? [h("li", { class: "hint" }, empty)] : [];
  };
  if (kinds.includes("oauth")) $("#tokens-oauth").replaceChildren(...of("oauth", "No apps connected. See Connect Claude."));
  if (kinds.includes("api")) $("#tokens-api").replaceChildren(...of("api", "No API tokens."));
  if (kinds.includes("runner")) {
    const runners = of("runner");
    $("#tokens-runner").replaceChildren(...runners);
    $("#runners-tokens").hidden = !runners.length;
  }
}

// The new token's secret is shown once: it goes when the sheet closes.
$("#account-sheet").addEventListener("close", () => { $("#token-secret").hidden = true; $("#token-secret").replaceChildren(); });

// loadRunnerTokens fills Runners' "Runners you registered".
export const loadRunnerTokens = () => renderTokens(["runner"]);

export async function createToken() {
  const name = $("#token-name").value.trim();
  if (!name) { $("#token-name").focus(); throw new Error("Name the token, after what will use it."); }
  const orgID = Number($("#token-org").value || state.me?.org?.id);
  const org = (state.me?.orgs || []).find((o) => o.id === orgID);
  if (!org) throw new Error("Pick the organization the token works in.");
  const write = $("#token-scope").value === "write";
  const pw = await askPassword(`Create the token “${name}”?`,
    `It ${write ? "reads and changes" : "reads"} everything you can in ${org.name}, and nothing in your other organizations.`);
  if (pw == null) return;
  const res = await api("POST", "/api/tokens", { name, org_id: org.id, scopes: write ? ["read", "write"] : ["read"], password: pw }, "");
  $("#token-secret").replaceChildren(
    h("p", {}, "Copy the token now: Dash doesn't show it again."),
    copyBlock(res.secret, "Token copied", { pre: true }),
    h("p", { class: "hint" }, "Send it as ", h("code", {}, "Authorization: Bearer <token>"), ` to Dash's API (/api/…) or MCP endpoint (/mcp). It works in ${org.name} until you revoke it here, change your password or leave the organization.`));
  $("#token-secret").hidden = false;
  $("#token-name").value = "";
  await renderTokens(["api"]);
}
