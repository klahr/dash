const $ = (s) => document.querySelector(s);
const { el, postJSON, post, ServerError, sentence, busy, busyForm, formParts, leave, CANT_REACH } = DashPage;
const loginForm = $("#login");
const totpForm = $("#totp");
const enrolCard = $("#enrol");
const signupForm = $("#signup");
const forgotForm = $("#forgot");
const resetForm = $("#reset");
const verifyForm = $("#verify");
const noticeCard = $("#notice");
const recoveryCard = $("#recovery-used");
let ticket = "";
let googleLink = ""; // a Google account waiting for this password to link it

DashPage.optionalImages();

function show(card) {
  for (const c of [loginForm, totpForm, enrolCard, signupForm, forgotForm, verifyForm, resetForm, noticeCard, recoveryCard]) c.hidden = c !== card;
  card.querySelector("input")?.focus();
}

function notice(text) {
  $("#notice-text").textContent = text;
  show(noticeCard);
}

// Only back to a live preview, the wall view, an invitation link, an org's subdomain
// (/go/<slug>, which checks its own next) or a link into the app (a view, task, goal,
// commit, card, Needs you item, All board or Releases: internal/applink, or a planner's
// /planning.html?card=): anything else could be an open redirect.
// web/login_test.go checks APP against applink's paths.
const SEG = String.raw`[^/?#\\\x00-\x20\x7f]+`;
const APP = new RegExp(String.raw`^\/(p\/${SEG}(\/[a-z]+(\/${SEG})?)?|planning(\/cards\/${SEG})?|planning\.html|needs(\/${SEG})?|all(\/tasks\/${SEG})?|releases(\/${SEG}(\/deploys\/${SEG})?)?|)(\?[^#\\\x00-\x20\x7f]*)?$`);

// An invitation's Sign-in link brings its token in the fragment
// (#invite=<token>), never in ?next, so it doesn't reach the server's logs;
// so does a Google sign-in's second step on the way back to one
// (#invite=<token>&google_totp=…), whose part stays for the code below.
const invite = (() => {
  const hash = new URLSearchParams(location.hash.slice(1));
  const t = hash.get("invite") || "";
  if (!/^[A-Za-z0-9_-]+$/.test(t)) return "";
  hash.delete("invite");
  history.replaceState(null, "", location.pathname + location.search + (hash.size ? `#${hash}` : ""));
  return t;
})();
const nextParam = () => (invite ? "/invite.html#" + invite : new URLSearchParams(location.search).get("next") || "");

function go() {
  const next = nextParam();
  const ok = /^\/preview\/[a-z0-9-]+(\?|$)/.test(next) || /^\/invite\.html#[A-Za-z0-9_-]+$/.test(next) ||
    /^\/go\/[a-z0-9-]+(\?|$)/.test(next) || /^\/wall(\?[A-Za-z0-9=&%_.+-]*)?$/.test(next) || APP.test(next);
  leave(ok ? next : "/");
}

// An org requires two-factor sign-in and this account hasn't set it up.
async function enrol() {
  show(enrolCard);
  const body = $("#enrol-body");
  try {
    await DashTwoFactor.enrol(body, {
      intro: "An organization you belong to requires a second step when you sign in: a code from an app on your phone.",
      done: go,
    });
  } catch (e) {
    body.replaceChildren(el("p", { class: "login-error" }, e.message));
  }
}

busyForm(loginForm, async () => {
  const err = $("#login-error");
  const { res, data } = await postJSON("/api/login", { username: loginForm.username.value, password: loginForm.password.value, link: googleLink });
  if (res.ok) {
    if (data.google_linked) googleLink = "";
    if (data.totp_required) {
      ticket = data.ticket;
      loginForm.password.value = "";
      totpForm.reset();
      $("#totp-error").textContent = "";
      show(totpForm);
    } else if (data.enrol_2fa) {
      await enrol();
    } else {
      go();
    }
    return;
  }
  err.textContent = sentence(data.error) || `Sign-in failed (${res.status})`;
  if (data.code === "password_reset_required") forgotButton(err);
  if (data.code === "unverified" && loginForm.username.value.includes("@")) {
    const email = loginForm.username.value.trim();
    err.append(" ", el("button", {
      type: "button", class: "link inline",
      onclick: async () => { const d = await submit(null, "/api/signup/resend", { email }); if (d) notice(d.message); },
    }, "Send the link again"));
  }
  loginForm.password.select();
});

let recoveryMode = false;
$("#totp-recovery").addEventListener("click", () => {
  recoveryMode = !recoveryMode;
  const input = totpForm.code;
  input.inputMode = recoveryMode ? "text" : "numeric";
  input.autocomplete = recoveryMode ? "off" : "one-time-code";
  $("#totp-label").textContent = recoveryMode ? "Recovery code" : "6-digit code";
  $("#totp-prompt").textContent = recoveryMode ? "Enter one of the recovery codes you saved. It works once." : "Enter the code from your authenticator app.";
  $("#totp-recovery").textContent = recoveryMode ? "Use the authenticator app instead" : "Use a recovery code instead";
  input.value = "";
  input.focus();
});

busyForm(totpForm, async () => {
  const { res, data } = await postJSON("/api/login/totp", { ticket, code: totpForm.code.value });
  if (res.ok) {
    if (data.recovery_used) {
      // Its own card, so the code form stays whole for a later sign-in in this tab.
      const left = data.recovery_codes_left;
      $("#recovery-used-text").textContent = `You signed in with a recovery code. ${left === 0 ? "You have none left" : `${left} left`}: make new ones under Account → Sign-in in the account menu${left < 3 ? " now" : ""}.`;
      // The server can ask for a new password in the same answer.
      changePasswordNext = !!data.change_password;
      show(recoveryCard);
      $("#recovery-continue").focus();
      return;
    }
    if (data.change_password) await passwordReset();
    else go();
    return;
  }
  if (data.code === "ticket_expired") {
    show(loginForm);
    $("#login-error").textContent = sentence(data.error);
    return;
  }
  $("#totp-error").textContent = sentence(data.error) || `Sign-in failed (${res.status})`;
  totpForm.code.select();
});

let changePasswordNext = false;
$("#recovery-continue").addEventListener("click", () => (changePasswordNext ? passwordReset() : go()));

$("#enrol-logout").addEventListener("click", async () => {
  await DashPage.signOut().catch(() => {});
  location.replace("/login.html");
});

// An administrator's incident response asked everyone for a new password.
// The old one may have leaked, so it doesn't choose the new one: a reset
// link does. A session still open from before (or a Google sign-in) can do
// nothing else, so it is signed out and the sign-in form says what to do.
async function passwordReset() {
  await DashPage.signOut().catch(() => {});
  show(loginForm);
  const err = $("#login-error");
  err.textContent = "An administrator of this Dash asked everyone to choose a new password, and your old one no longer signs in. " +
    ($("#to-forgot").hidden ? "Ask a platform admin for a reset link to choose a new one." : "Choose a new one with “Forgot password?”, or ask a platform admin for a reset link.");
  forgotButton(err);
}

// forgotButton adds a button to the forgot-password form after err, when
// this Dash sends email.
function forgotButton(err) {
  if ($("#to-forgot").hidden) return;
  err.append(" ", el("button", { type: "button", class: "link inline", onclick: () => $("#to-forgot").click() }, "Forgot password?"));
}

// Sent here by the server to choose a new password (signed in already).
if (new URLSearchParams(location.search).has("change")) {
  fetch("/api/me").then(async (res) => {
    if (!res.ok) return;
    const me = await res.json();
    if (me.needs_password) await passwordReset();
    else if (me.needs_2fa) await enrol();
    else go();
  }).catch(() => {});
}

// Sent here by the server to set up two-factor sign-in (signed in already).
if (new URLSearchParams(location.search).has("enrol")) {
  fetch("/api/me").then(async (res) => {
    if (!res.ok) return;
    const me = await res.json();
    if (me.needs_2fa) await enrol();
    else go();
  }).catch(() => {});
}

// ---- signup, verification and password reset by email ----

// submit posts body to path for a form (or none), and shows what the server
// says: the same message whether or not the address has an account.
// It returns the server's answer, or null after an error.
async function submit(form, path, body) {
  try {
    return (await busy(form ? formParts(form) : {}, () => post(path, body))) ?? null;
  } catch (e) {
    notice(e instanceof ServerError ? e.message : CANT_REACH);
    return null;
  }
}

for (const b of document.querySelectorAll(".to-login")) {
  b.addEventListener("click", () => { history.replaceState(null, "", location.pathname + location.search); show(loginForm); });
}
$("#to-signup").addEventListener("click", () => show(signupForm));
$("#to-forgot").addEventListener("click", () => {
  if (loginForm.username.value.includes("@")) forgotForm.email.value = loginForm.username.value.trim();
  show(forgotForm);
});

signupForm.addEventListener("submit", async (e) => {
  e.preventDefault();
  const data = await submit(signupForm, "/api/signup", { email: signupForm.email.value });
  if (data) { signupForm.reset(); notice(data.message); }
});

forgotForm.addEventListener("submit", async (e) => {
  e.preventDefault();
  const data = await submit(forgotForm, "/api/password/forgot", { email: forgotForm.email.value });
  if (data) notice(data.message);
});

let verifyToken = "";
verifyForm.addEventListener("submit", async (e) => {
  e.preventDefault();
  const data = await submit(verifyForm, "/api/signup/verify", { token: verifyToken, password: verifyForm.password.value });
  if (data) leave("/");
});

let resetToken = "";
resetForm.addEventListener("submit", async (e) => {
  e.preventDefault();
  const data = await submit(resetForm, "/api/password/reset", { token: resetToken, password: resetForm.password.value });
  if (!data) return;
  resetForm.reset();
  history.replaceState(null, "", location.pathname);
  show(loginForm);
  loginForm.username.value = data.username || "";
  loginForm.password.focus();
  $("#login-error").textContent = "";
  loginForm.querySelector("p").textContent = "Password changed. Sign in with your new password.";
});

// Sign in with Google, when this Dash (or the org being signed in to) has
// it: the org is the one /go/<slug> in ?next leads to.
async function setupGoogle() {
  const next = new URLSearchParams(location.search).get("next") || "";
  const org = (next.match(/^\/go\/([a-z0-9-]+)/) || [])[1] || new URLSearchParams(location.search).get("org") || "";
  try {
    const res = await fetch("/api/auth/google" + (org ? `?org=${encodeURIComponent(org)}` : ""));
    if (!res.ok) return;
    const g = await res.json();
    if (!g.enabled) return;
    const q = new URLSearchParams();
    if (org) q.set("org", org);
    if (next) q.set("next", next);
    for (const area of document.querySelectorAll(".google-area")) {
      const a = area.querySelector("a");
      a.href = g.start + (q.size ? `?${q}` : "");
      // Back to an invitation: its token goes in a form's body, never in a URL.
      if (invite) {
        a.addEventListener("click", (e) => {
          e.preventDefault();
          const f = el("form", { method: "POST", action: g.start },
            el("input", { type: "hidden", name: "next", value: "/invite.html#" + invite }));
          document.body.append(f);
          f.submit();
        });
      }
      area.hidden = false;
    }
  } catch {}
}
setupGoogle();

// Links from emails carry their token in the fragment, which isn't sent to
// the server or in a Referer; so do Google sign-ins that need a second step.
(async () => {
  const hash = new URLSearchParams(location.hash.slice(1));
  if (hash.has("google_totp")) {
    // Google signed in; the authenticator code is still to come.
    ticket = hash.get("google_totp");
    history.replaceState(null, "", location.pathname + location.search);
    totpForm.reset();
    show(totpForm);
  } else if (hash.has("google_link")) {
    googleLink = hash.get("google_link");
    history.replaceState(null, "", location.pathname + location.search);
    loginForm.querySelector("p").textContent = "Sign in with your password once to link your Google account. After that, Google signs you in.";
  }
  let status = { open: false, password_reset: false };
  try {
    const res = await fetch("/api/signup");
    if (res.ok) status = await res.json();
  } catch {}
  $("#to-signup").hidden = !status.open;
  $("#to-forgot").hidden = !status.password_reset;
  // The links are set even for the two-factor step, which falls back to the
  // login form when its ticket expires; but that step stays on screen.
  if (hash.has("google_totp")) return;
  if (hash.has("verify")) {
    verifyToken = hash.get("verify");
    history.replaceState(null, "", location.pathname);
    show(verifyForm);
  } else if (hash.has("reset")) {
    resetToken = hash.get("reset");
    history.replaceState(null, "", location.pathname);
    show(resetForm);
  } else if (location.hash === "#forgot" && status.password_reset) {
    show(forgotForm);
  } else if (location.hash === "#signup" && status.open) {
    show(signupForm);
  }
})();
