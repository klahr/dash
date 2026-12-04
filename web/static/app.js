// Dash web client. REST for state, /ws/events for live updates,
// /ws/chat for streaming answers, /ws/proc/:id for terminals.
//
// This file boots the app; the rest is in app/, one module per part of it,
// all imported here. Shared state is in app/state.js, DOM helpers in
// app/dom.js, the REST client in app/api.js and toasts and dialogs in
// app/dialogs.js. Modules import each other in cycles, so a module's
// top-level code can run before a module it imports has: what it uses as it
// loads should be in those four or be function declarations (hoisted), not
// other modules' constants. In event handlers, anything may be used.

import "./app/store.js";
import "./app/dom.js";
import "./app/viewport.js";
import "./app/api.js";
import "./app/livesocket.js"; // before events.js, which uses it as it loads
import { fail } from "./app/dialogs.js";
import "./app/lightbox.js";
import "./app/attachments.js";
import "./app/autosave.js";
import "./app/sheetdraft.js";
import "./app/todoform.js";
import "./app/state.js";
import "./app/menudrawer.js";
import "./app/nav.js";
import { connectAll } from "./app/events.js";
import "./app/github.js";
import "./app/projects.js";
import "./app/planner.js";
import "./app/plannerclaude.js"; // planning.html's; nothing on the app's page
import "./app/board.js";
import { renderBoard } from "./app/branches.js";
import "./app/chatparts.js";
import "./app/activity.js";
import "./app/agents.js";
import "./app/todos.js";
import "./app/detailpane.js";
import "./app/detail.js";
import "./app/inlineedit.js";
import "./app/preview.js";
import "./app/liveedit.js";
import "./app/drawmode.js";
import "./app/screenshots.js";
import "./app/diffedit.js";
import "./app/accountsheet.js";
import "./app/install.js";
import "./app/dictation.js";
import "./app/speech.js";
import "./app/voice.js";
import "./app/voicemode.js";
import "./app/prefs.js";
import "./app/labelpicker.js";
import "./app/runners.js";
import "./app/account.js";
import "./app/admin.js";
import "./app/lockdown.js";
import "./app/notice.js";
import "./app/roles.js";
import "./app/myaccount.js";
import "./app/glide.js";
import "./app/carddrag.js";
import "./app/swipe.js";
import "./app/avatar.js";
import "./app/people.js";
import "./app/stars.js";
import "./app/status.js";
import "./app/billing.js";
import "./app/tokens.js";
import "./app/mcpservers.js";
import "./app/teamsetup.js";
import "./app/wallview.js";
import "./app/teamusage.js";
import "./app/notifications.js";
import "./app/pushsub.js";
import "./app/review.js";
import "./app/needs.js";
import "./app/releasesview.js";
import "./app/pipeline.js";
import "./app/allboard.js";
import "./app/runstats.js";
import { loadUsage, renderUsage } from "./app/usage.js";
import "./app/actions.js";
import "./app/origin.js";
import "./app/settings.js";
import "./app/spending.js";
import "./app/claudefiles.js";
import "./app/webhooks.js";
import "./app/notifysettings.js";
import "./app/claudestatus.js";
import "./app/backend.js";
import { chatRunner } from "./app/chat.js";
import "./app/chatpane.js";
import "./app/timeline.js";
import "./app/goals.js";
import "./app/deploys.js";
import "./app/planning.js";
import "./app/planningview.js";
import "./app/popmenu.js";
import "./app/parents.js";
import "./app/terminal.js";
import "./app/try.js";
import "./app/commitpreview.js";
import "./app/hints.js";
import "./app/history.js";
import "./app/releaseform.js";
import "./app/releases.js";
import "./app/files.js";
import "./app/dnd.js";
import "./app/hovercard.js";
import "./app/tags.js";
import "./app/scans.js";
import "./app/groupcombine.js";
import { setMode } from "./app/vim.js";
import "./app/palette.js";
import "./app/updates.js";
import "./app/routes.js";
import "./app/router.js";

// ------------------------------------------------------------------ boot
renderBoard();
setMode();
setInterval(() => { if (!document.hidden) renderBoard(); }, 30000); // keep "4m"/"2h" current
// Keep the usage pace current; on a hub that doesn't run Claude, fetch your
// runner's latest report too (runners report without an event).
setInterval(() => {
  if (document.hidden) return;
  if (chatRunner.info?.local === false) loadUsage().catch(() => renderUsage());
  else renderUsage();
}, 60000);
connectAll().catch(fail);
// Pick up computers that were offline at start (or came back) every minute.
setInterval(() => { if (!document.hidden) connectAll().catch(() => {}); }, 60000);
