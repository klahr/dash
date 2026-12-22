package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/klahr/dash/internal/agent"
	"github.com/klahr/dash/internal/api"
	"github.com/klahr/dash/internal/auth"
	"github.com/klahr/dash/internal/billing"
	"github.com/klahr/dash/internal/branding"
	"github.com/klahr/dash/internal/buildinfo"
	"github.com/klahr/dash/internal/ci"
	"github.com/klahr/dash/internal/claudecli"
	"github.com/klahr/dash/internal/claudestatus"
	"github.com/klahr/dash/internal/disk"
	"github.com/klahr/dash/internal/dispatch"
	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/hardware"
	"github.com/klahr/dash/internal/hub"
	"github.com/klahr/dash/internal/liveedit"
	"github.com/klahr/dash/internal/localrun"
	"github.com/klahr/dash/internal/mail"
	"github.com/klahr/dash/internal/mcpext"
	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/memlimit"
	"github.com/klahr/dash/internal/metrics"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/notify"
	"github.com/klahr/dash/internal/orgdomain"
	"github.com/klahr/dash/internal/peer"
	"github.com/klahr/dash/internal/perm"
	"github.com/klahr/dash/internal/preview"
	"github.com/klahr/dash/internal/queue"
	"github.com/klahr/dash/internal/runner"
	"github.com/klahr/dash/internal/runnerctl"
	"github.com/klahr/dash/internal/scan"
	"github.com/klahr/dash/internal/screenshot"
	"github.com/klahr/dash/internal/store"
	boardsync "github.com/klahr/dash/internal/tracker"
	"github.com/klahr/dash/internal/tunnel"
	"github.com/klahr/dash/internal/usage"
	"github.com/klahr/dash/web"
)

// fatal logs msg with its key-value pairs and exits: a setting Dash can't
// start with.
func fatal(msg string, args ...any) {
	slog.Error(msg, args...)
	os.Exit(1)
}

// options are the command line of `dash` and `dash runner`.
type options struct {
	runnerMode bool
	home       string
	mode       string // runnerctl.ModeHub or ModeRunner

	showVersion                      bool
	addr, tlsCert, tlsKey            string
	addrSet                          bool // -addr given
	trustProxy                       bool
	loginPerIP, loginGlobal          int
	loginWindow                      time.Duration
	authLogDays                      int
	cleanupDays, logMaxMB            int
	backupDir                        string
	backupKeep                       int
	backupEvery                      time.Duration
	logFormat, logLevel, metricsAddr string
	logFile                          string
	dataDir, projectRoot             string
	parallel                         int
	claudeBin, claudeArgs            string
	codexBin, codexArgs              string
	geminiBin, geminiArgs            string
	claudeACPBin, claudeACPArgs      string
	claudeSandbox                    string
	taskMemory                       string
	lowPriority                      string
	signCommits                      bool
	chatBackend, chatTools           string
	chatAllow                        []string
	chatCommandTimeout               time.Duration
	pauseAt                          bool // -pause-at was given: a no-op now
	askPerms                         bool
	editor                           string
	autoTitles                       bool
	titleModel, machine              string
	publicURL, previewDomain         string
	orgDomain, orgReserved           string
	webhookPrivate, allowUnsafe      string
	mcpPrivate                       string
	previewIdle, scanTimeout         time.Duration
	scanSchedules                    bool
	envFile                          string
	signup                           bool
	smtpHost                         string
	smtpPort                         int
	smtpUser, smtpFrom               string
	stripeKey, stripeWebhook         string
	stripePrice, stripeIndividual    string
	trialDays                        int
	billingGrace                     time.Duration
	brandName, sourceURL             string
	termsURL, privacyURL             string
	termsFile, privacyFile           string
	contactEmail, logo               string
	landing                          bool
	teamPrice, pricingURL            string
	individualPrice                  string
	runnerGrace                      time.Duration
	removed, ignored                 []string // removed flags, and a runner's flags given to the hub
	hubServer, regCode               string   // runner
	offlineGrace                     time.Duration
	hubCommands                      bool // -hub-commands was given: a no-op now
	githubProtocol                   string
	envFlags                         []envFlag // the flags resolveEnv fills in from the environment
}

// envFlag is a string flag that falls back to an environment variable.
type envFlag struct {
	p   *string
	env string
}

// envFlag registers a string flag (default empty) that resolveEnv fills in
// from the variable env when the command line leaves it empty, after the env
// file is read. The usage gets "(or $env)" unless it names $env already.
func (o *options) envFlag(f *flag.FlagSet, p *string, name, env, usage string) {
	if !strings.Contains(usage, "$"+env) {
		usage += " (or $" + env + ")"
	}
	f.StringVar(p, name, "", usage)
	o.envFlags = append(o.envFlags, envFlag{p, env})
}

// parseFlags reads the command line (without `runner`) into options.
func parseFlags(args []string, runnerMode bool) *options {
	o := &options{runnerMode: runnerMode}
	o.home, _ = os.UserHomeDir()
	f := flag.CommandLine
	f.BoolVar(&o.showVersion, "version", false, "print the version and exit (also: dash version)")
	f.StringVar(&o.addr, "addr", "127.0.0.1:7788", "listen address; to reach Dash from other devices use HTTPS (-tls-cert, or a proxy with -trust-proxy)")
	f.StringVar(&o.tlsCert, "tls-cert", "", "serve HTTPS with this certificate (PEM), e.g. from certbot or `tailscale cert`")
	f.StringVar(&o.tlsKey, "tls-key", "", "private key for -tls-cert")
	f.BoolVar(&o.trustProxy, "trust-proxy", false, "trust X-Forwarded-Proto/-For/-Host from a reverse proxy that terminates TLS (Caddy, nginx, a Cloudflare Tunnel, Tailscale Serve)")
	f.IntVar(&o.loginPerIP, "login-max-failures", -1, fmt.Sprintf("failed sign-ins from one address within -login-window before it is locked out until the window passes (default $DASH_LOGIN_MAX_FAILURES, else %d)", auth.DefaultLockout.PerIP))
	f.IntVar(&o.loginGlobal, "login-global-failures", -1, fmt.Sprintf("failed sign-ins from all addresses together within -login-window before every new sign-in is refused until the window passes; signed-in sessions carry on; 0 = no global limit (default $DASH_LOGIN_GLOBAL_FAILURES, else %d)", auth.DefaultLockout.Global))
	f.DurationVar(&o.loginWindow, "login-window", 0, fmt.Sprintf("the window failed sign-ins are counted in (default $DASH_LOGIN_WINDOW, else %s)", auth.DefaultLockout.Window))
	f.IntVar(&o.authLogDays, "auth-log-days", -1, fmt.Sprintf("keep sign-in log entries (with IP addresses) this many days; 0 = keep them all (default $DASH_AUTH_LOG_DAYS, else %d)", defaultAuthLogDays))
	f.IntVar(&o.cleanupDays, "cleanup-days", 14, "daily cleanup: remove worktrees of tasks that failed this many days ago, plus orphaned worktrees, branches, logs and uploads (0 = off)")
	f.IntVar(&o.logMaxMB, "log-max-mb", 32, "cap each task's and scan run's log files at this many MB: a longer log keeps its newest half (0 = no cap)")
	o.envFlag(f, &o.backupDir, "backup-dir", "DASH_BACKUP_DIR", "write a timestamped backup of the database (dash-<time>.db) to this directory every -backup-every; empty = off (or $DASH_BACKUP_DIR)")
	f.IntVar(&o.backupKeep, "backup-keep", -1, "keep this many backups in -backup-dir, removing older ones; 0 = keep all (default $DASH_BACKUP_KEEP, else 7)")
	f.DurationVar(&o.backupEvery, "backup-every", 0, "how often to back up to -backup-dir (default $DASH_BACKUP_EVERY, else 24h)")
	o.envFlag(f, &o.logFormat, "log-format", "DASH_LOG_FORMAT", "log as text (key=value lines) or json (one object per line, for log shippers) (default $DASH_LOG_FORMAT, else text)")
	o.envFlag(f, &o.logLevel, "log-level", "DASH_LOG_LEVEL", "log debug, info, warn or error and above (default $DASH_LOG_LEVEL, else info)")
	f.StringVar(&o.logFile, "log-file", "", "append the log to this file instead of standard error (kept under 10 MB: a larger one moves to <file>.1); on Windows the console window is hidden unless it is shared with a shell")
	o.envFlag(f, &o.metricsAddr, "metrics-addr", "DASH_METRICS_ADDR", "serve /metrics (Prometheus) and /healthz on this extra listener, e.g. 127.0.0.1:9090; only on loopback unless $DASH_METRICS_TOKEN is set (or $DASH_METRICS_ADDR; see docs/deploy.md#monitoring)")
	defaultData, mode := runnerctl.HubData(o.home), runnerctl.ModeHub
	if runnerMode {
		defaultData, mode = runnerctl.RunnerData(o.home), runnerctl.ModeRunner
	}
	o.mode = mode
	f.StringVar(&o.dataDir, "data", defaultData, "state, logs and worktrees (a hub and a runner on one computer need different ones)")
	f.StringVar(&o.projectRoot, "projects", "", "where new projects are created (default $DASH_PROJECTS, else ~/dash-projects)")
	f.IntVar(&o.parallel, "parallel", 3, "max tasks executed concurrently")
	f.StringVar(&o.claudeBin, "claude", "claude", "Claude Code binary used to execute tasks")
	f.StringVar(&o.claudeArgs, "claude-args", "--permission-mode acceptEdits --allowedTools Bash",
		"extra flags for `claude -p` (space separated), e.g. --allowedTools / --model")
	f.StringVar(&o.codexBin, "codex", "codex", "Codex CLI binary used to execute the tasks of projects whose agent is Codex (see docs/codex.md)")
	f.StringVar(&o.codexArgs, "codex-args", "", "extra flags for `codex exec` (space separated), e.g. --model / -c key=value")
	f.StringVar(&o.geminiBin, "gemini", "gemini", "Gemini CLI binary used to execute the tasks of projects whose agent is Gemini CLI (see docs/acp-agents.md)")
	f.StringVar(&o.geminiArgs, "gemini-args", "", "extra flags for `gemini --acp` (space separated) in task runs")
	f.StringVar(&o.claudeACPBin, "claude-acp", agent.ClaudeACPBin, "Claude Code ACP translator (@agentclientprotocol/claude-agent-acp) used to execute the tasks of projects whose agent is Claude Code (ACP), for comparison with the native agent (see docs/acp-agents.md)")
	f.StringVar(&o.claudeACPArgs, "claude-acp-args", "", "extra flags for `claude-agent-acp` (space separated) in task runs")
	o.envFlag(f, &o.claudeSandbox, "claude-sandbox", "DASH_CLAUDE_SANDBOX",
		"a command (space separated) that runs Claude for tasks and scans, given claude and its flags, e.g. a script that runs it as a user with fewer rights or in a container (default $DASH_CLAUDE_SANDBOX; see docs/sandbox.md)")
	o.envFlag(f, &o.taskMemory, "task-memory", memlimit.Env,
		"memory limit of each task's processes (and all tasks' together), as a share of RAM (75%), a size (48G) or off; a task over it is killed and fails, the runner keeps running; Linux, in the service dash runner install sets up (default $"+memlimit.Env+", else "+memlimit.Default+"; see docs/several-computers.md#task-memory)")
	o.envFlag(f, &o.lowPriority, "low-priority", localrun.PriorityEnv,
		"on or off: run tasks' agents and their setup and test commands (and everything they start: builds, headless Chromes) at low CPU priority, so the computer's desktop stays responsive (default $"+localrun.PriorityEnv+", else on; see docs/several-computers.md#low-priority)")
	f.BoolVar(&o.signCommits, "sign-commits", false, "GPG/SSH-sign commits Dash makes (needs a non-interactive signing agent)")
	f.StringVar(&o.chatBackend, "chat", "claude-code",
		"chat backend: claude-code (uses the claude CLI login, e.g. a subscription) or api (Anthropic API key)")
	f.StringVar(&o.chatTools, "chat-tools", agent.ChatShell,
		"claude-code chat tools: shell (every tool, your Claude Code settings and MCP servers, as in a terminal; you approve calls they don't allow in the chat) or readonly (Read, Grep, Glob)")
	f.Func("chat-allow", "a tool the shell chat may use without asking, as for --allowedTools, e.g. \"Bash(ssh user@host *)\" (repeatable)", func(s string) error {
		o.chatAllow = append(o.chatAllow, s)
		return nil
	})
	f.DurationVar(&o.chatCommandTimeout, "chat-command-timeout", agent.DefaultShellTimeout, "how long a command run from a chat with a leading ! may run before it is stopped")
	// Removed: the queue pauses only when a window's limit is reached. Still
	// accepted (hidden from -h) so an old start command keeps working.
	f.Func("pause-at", "removed, no effect", func(string) error {
		o.pauseAt = true
		return nil
	})
	f.BoolVar(&o.askPerms, "permission-prompts", true, "send Claude's permission requests to the UI instead of denying them")
	o.envFlag(f, &o.editor, "editor", "DASH_EDITOR", "command that opens a worktree on this machine, e.g. \"code\" (or $DASH_EDITOR)")
	f.BoolVar(&o.autoTitles, "auto-titles", true, "name tasks created without a title and summarise finished ones (a short claude call with -title-model)")
	f.StringVar(&o.titleModel, "title-model", "haiku", "model for automatic titles and summaries")
	hostname, _ := os.Hostname()
	f.StringVar(&o.machine, "name", strings.ToLower(strings.Split(hostname, ".")[0]), "this computer's name in the dashboard")
	o.envFlag(f, &o.publicURL, "public-url", "DASH_PUBLIC_URL", "public HTTPS origin (e.g. https://dash.example.com) that serves /mcp with OAuth for claude.ai custom connectors and, on a hub, takes GitHub webhooks for builds (see docs/github-webhooks.md); empty = off (or $DASH_PUBLIC_URL)")
	o.envFlag(f, &o.previewDomain, "preview-domain", "DASH_PREVIEW_DOMAIN", "serve each task's live preview at https://<task>.<this domain>, e.g. preview.dash.example.com; needs a wildcard DNS record and certificate (see docs/previews.md; or $DASH_PREVIEW_DOMAIN)")
	o.envFlag(f, &o.orgDomain, "org-domain", "DASH_ORG_DOMAIN", "serve each organization at https://<slug>.<this domain>, e.g. dash.example.com; needs a wildcard DNS record and certificate (see docs/deploy.md; or $DASH_ORG_DOMAIN). Empty = off")
	o.envFlag(f, &o.orgReserved, "org-reserved", "DASH_ORG_RESERVED", "comma-separated subdomains no organization may take, replacing the defaults ("+strings.Join(store.DefaultReservedSlugs, ",")+"); the preview domain's label is always reserved (or $DASH_ORG_RESERVED)")
	o.envFlag(f, &o.webhookPrivate, "webhook-private", "DASH_WEBHOOK_PRIVATE", "let outgoing notification webhooks reach private, loopback and link-local addresses: on, off, or empty = on unless Stripe billing is configured, signup is open or Dash is internet-facing (-public-url or -trust-proxy), i.e. on an invite-only private Dash (or $DASH_WEBHOOK_PRIVATE)")
	o.envFlag(f, &o.mcpPrivate, "mcp-private", "DASH_MCP_PRIVATE", "let users' remote MCP servers (Account → MCP servers) and their sign-in be on private, loopback and link-local addresses, and http on localhost: on or off (default off; or $DASH_MCP_PRIVATE)")
	o.envFlag(f, &o.allowUnsafe, "allow-unsafe", "DASH_ALLOW_UNSAFE", "start an internet-facing Dash (-public-url or -trust-proxy) despite these failed safety checks, with a warning: comma-separated "+strings.Join(exposureChecks, ",")+", or all (see docs/deploy.md; or $DASH_ALLOW_UNSAFE)")
	f.DurationVar(&o.previewIdle, "preview-idle", preview.DefaultIdle, "stop a live preview after this long without traffic")
	f.DurationVar(&o.scanTimeout, "scan-timeout", scan.DefaultRunTimeout, "stop a scan's Claude run after this long and mark it failed")
	f.BoolVar(&o.scanSchedules, "scan-schedules", true, "run scans (.dash/scans) on their schedules; off = only when started by hand")
	f.StringVar(&o.envFile, "env", ".env", "file with DASH_USERNAME / DASH_PASSWORD (real env vars take precedence)")
	f.BoolVar(&o.signup, "signup", false, "open signup: anyone may create an account with their email address (needs SMTP and -public-url; see docs/signup.md; or DASH_SIGNUP=1)")
	o.envFlag(f, &o.smtpHost, "smtp-host", "DASH_SMTP_HOST", "SMTP server for signup, password-reset and summary emails (or $DASH_SMTP_HOST)")
	f.IntVar(&o.smtpPort, "smtp-port", 0, "SMTP port: 587 (STARTTLS) or 465 (TLS) (default $DASH_SMTP_PORT, else 587)")
	o.envFlag(f, &o.smtpUser, "smtp-user", "DASH_SMTP_USERNAME", "SMTP username, with $DASH_SMTP_PASSWORD (or $DASH_SMTP_USERNAME)")
	o.envFlag(f, &o.smtpFrom, "smtp-from", "DASH_SMTP_FROM", "From address of Dash's emails, e.g. \"Dash <dash@example.com>\" (or $DASH_SMTP_FROM)")
	o.envFlag(f, &o.stripeKey, "stripe-secret-key", "STRIPE_SECRET_KEY", "Stripe secret key: turns on per-seat billing of orgs with two or more members (see docs/billing.md; or $STRIPE_SECRET_KEY)")
	o.envFlag(f, &o.stripeWebhook, "stripe-webhook-secret", "STRIPE_WEBHOOK_SECRET", "signing secret of the Stripe webhook endpoint /api/billing/webhook (or $STRIPE_WEBHOOK_SECRET)")
	o.envFlag(f, &o.stripePrice, "stripe-price", "STRIPE_PRICE_ID", "Stripe price id (price_…) of the recurring per-seat price (or $STRIPE_PRICE_ID)")
	o.envFlag(f, &o.stripeIndividual, "stripe-individual-price", "STRIPE_INDIVIDUAL_PRICE_ID", "Stripe price id (price_…) of a recurring price individuals are asked, not made, to pay; unset: individuals are free (or $STRIPE_INDIVIDUAL_PRICE_ID)")
	f.IntVar(&o.trialDays, "billing-trial-days", -1, fmt.Sprintf("trial of an org's first subscription, in days; 0 = none (default $DASH_BILLING_TRIAL_DAYS, else %d)", billing.DefaultTrialDays))
	f.DurationVar(&o.billingGrace, "billing-grace", 0, fmt.Sprintf("how long an org may need a subscription it doesn't have before its board becomes read-only (default $DASH_BILLING_GRACE, else %s)", billing.DefaultGrace))
	o.envFlag(f, &o.brandName, "brand-name", "DASH_BRAND_NAME", "product name in page titles, the sign-in pages and emails (default \"Dash\"; or $DASH_BRAND_NAME; see docs/branding.md)")
	o.envFlag(f, &o.sourceURL, "source-url", "DASH_SOURCE_URL", "the \"Source code\" link in every page's footer, for the AGPL (default the upstream repository; or $DASH_SOURCE_URL)")
	o.envFlag(f, &o.termsURL, "terms-url", "DASH_TERMS_URL", "terms of service, linked in the footer (or $DASH_TERMS_URL)")
	o.envFlag(f, &o.privacyURL, "privacy-url", "DASH_PRIVACY_URL", "privacy policy, linked in the footer (or $DASH_PRIVACY_URL)")
	o.envFlag(f, &o.termsFile, "terms-file", "DASH_TERMS_FILE", "an HTML file with your terms of service, served at /terms and linked in the footer (or $DASH_TERMS_FILE)")
	o.envFlag(f, &o.privacyFile, "privacy-file", "DASH_PRIVACY_FILE", "an HTML file with your privacy policy, served at /privacy and linked in the footer (or $DASH_PRIVACY_FILE)")
	o.envFlag(f, &o.contactEmail, "contact-email", "DASH_CONTACT_EMAIL", "address people can write to, in the footer and emails (or $DASH_CONTACT_EMAIL)")
	o.envFlag(f, &o.logo, "logo", "DASH_LOGO", "image file shown instead of Dash's mark on the pages (or $DASH_LOGO)")
	f.BoolVar(&o.landing, "landing", false, "show a landing page at / to visitors who aren't signed in, instead of the sign-in page (or DASH_LANDING=1)")
	o.envFlag(f, &o.teamPrice, "team-price", "DASH_TEAM_PRICE", "the team plan's price on the landing page, as shown, e.g. \"€5 per seat / month\" (or $DASH_TEAM_PRICE)")
	o.envFlag(f, &o.individualPrice, "individual-price", "DASH_INDIVIDUAL_PRICE", "the individual price on the landing page and in Billing, as shown, e.g. \"€5 / month\" (or $DASH_INDIVIDUAL_PRICE)")
	o.envFlag(f, &o.pricingURL, "pricing-url", "DASH_PRICING_URL", "where the landing page's \"see pricing\" links to when -team-price isn't set (or $DASH_PRICING_URL)")
	// Removed flags, still accepted so an old start command keeps working.
	for _, name := range removedFlags {
		f.Func(name, "removed and ignored: the hub never runs Claude or tasks itself", func(string) error {
			o.removed = append(o.removed, name)
			return nil
		})
	}
	f.DurationVar(&o.runnerGrace, "runner-grace", dispatch.DefaultGrace, "fail the tasks of a runner that has been offline this long, ready to be queued again (hub)")
	if runnerMode {
		f.Init("dash runner", flag.ExitOnError)
		f.Usage = func() {
			fmt.Fprintf(f.Output(), "usage: dash runner [flags]          run this computer as a runner of a hub\n"+
				"       dash runner %s [-h]\n\nflags:\n", strings.Join(runnerctl.Commands, "|"))
			printFlags(f, func(name string) bool {
				return slices.Contains(hubOnlyFlags, name) || slices.Contains(removedFlags, name) || name == "hub-commands" || name == "pause-at"
			})
		}
		f.StringVar(&o.hubServer, "server", "", "the hub's URL, e.g. https://dash.example.com (saved after registering)")
		f.StringVar(&o.regCode, "code", "", "registration code from the hub's Runners page (only the first time, or to register again)")
		f.DurationVar(&o.offlineGrace, "offline-grace", 10*time.Minute, "when the hub has been unreachable this long, stop running tasks and mark them interrupted (0 = never)")
		o.envFlag(f, &o.githubProtocol, "github-protocol", "DASH_GITHUB_PROTOCOL", "how this runner clones, fetches and pushes the hub's GitHub projects: auto (ssh, else https with gh's login when this computer's SSH can't read the repository), ssh (git@github.com:…, with this computer's SSH keys) or https (https://github.com/…, with gh's login or a git credential helper) (default $DASH_GITHUB_PROTOCOL, else auto); a project's clone URL, when set, is used as it is")
		// Deprecated: a runner always takes commands from the hub. Still
		// accepted (hidden from -h) so an old start command keeps working.
		f.BoolFunc("hub-commands", "deprecated, no effect", func(string) error {
			o.hubCommands = true
			return nil
		})
	} else {
		f.Usage = func() {
			fmt.Fprintf(f.Output(), "usage: dash [flags]          run the hub, the dashboard (see dash runner -h for a runner's flags)\n"+
				"       dash version|healthcheck|backup|reset-2fa|lockdown\n\nflags:\n")
			printFlags(f, func(name string) bool {
				return slices.Contains(runnerFlags, name) || slices.Contains(removedFlags, name) || name == "pause-at"
			})
		}
	}
	_ = f.Parse(args)
	f.Visit(func(fl *flag.Flag) {
		o.addrSet = o.addrSet || fl.Name == "addr"
		// The hub runs no tasks, Claude or commands: the flags about those
		// are a runner's. Old start commands may still pass them.
		if !runnerMode && slices.Contains(runnerFlags, fl.Name) {
			o.ignored = append(o.ignored, fl.Name)
		}
	})
	return o
}

// resolveEnv fills in the settings left empty on the command line from the
// environment (after the env file is read).
func (o *options) resolveEnv() {
	for _, e := range o.envFlags {
		*e.p = envOr(*e.p, e.env)
	}
	o.landing = o.landing || envBool("DASH_LANDING")
}

// sandbox is the command that runs Claude for tasks and scans
// (-claude-sandbox), or nil to run it directly.
func (o *options) sandbox() []string { return strings.Fields(o.claudeSandbox) }

// app is a running hub or runner: what the startup phases make and wire up.
type app struct {
	o                                   *options
	user, pass                          string
	ctx                                 context.Context
	stop                                context.CancelFunc
	useTLS                              bool
	events                              *hub.Hub
	storeEvents, procEvents, permEvents *teePublisher
	st                                  *store.Store
	authn                               *auth.Auth
	oauth                               *auth.OAuth
	git                                 *gitops.Git
	procs                               *runner.Manager
	previews                            *preview.Manager
	tracker                             *usage.Tracker
	agent                               agent.Provider
	agents                              *agent.Set
	cli                                 *claudecli.Monitor
	perms                               *perm.Broker
	todoLog                             *queue.TodoLog
	merges                              *queue.MergeQueue
	todos                               *queue.TodoEngine
	shots                               *screenshot.Capturer
	small                               agent.Titler
	scans                               *scan.Runner
	scheduler                           *scan.Scheduler
	builds                              *ci.Watcher
	apiSrv                              *api.Server
	exposed                             exposure
	metricsToken                        string
	boards                              *boardsync.Manager // hub
	runnerCreds                         tunnel.Credentials // runner
	reporter                            *dispatch.Reporter // runner
	update                              *selfUpdate        // runner
	mcpURL, permURL                     string
	ln                                  net.Listener // -addr, bound before any state is made
	madeUpUser                          bool         // a runner's "runner" account, which nobody signs in with
}

// start starts Dash with the options and serves until it is stopped. A
// runner returns its selfUpdate, which says whether it stopped to restart
// on an updated binary.
func start(o *options) *selfUpdate {
	a := &app{o: o}
	if o.runnerMode {
		a.update = newSelfUpdate(o.dataDir) // first: a binary that crashes on start is put back
	}
	// Bind -addr before making the data directory, the database or the
	// first account, so a busy port stops Dash before it changes anything.
	// A runner without -addr listens only through its tunnel.
	if !o.runnerMode || o.addrSet {
		a.ln = listen(o.addr)
		defer a.ln.Close()
	}
	a.openState()
	defer a.st.Close()
	a.configureOrgDomain()
	a.resolveProjectRoot()
	a.configureSecretKey()
	a.configureGoogle()
	a.configureOAuthTLS()

	stopOn := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if runnerctl.Supervised {
		// Its console has no window, so no one presses Ctrl+C in it: a
		// Ctrl+C is a program it started sending one to the whole console
		// (GenerateConsoleCtrlEvent to group 0). Not a reason to stop. The
		// supervisor is stopped with the process tree, without signals.
		// Caught, not ignored: Windows ends a process whose Go handler
		// passes the event on.
		ignored := make(chan os.Signal, 1)
		signal.Notify(ignored, os.Interrupt)
		go func() {
			for range ignored {
				slog.Warn("runner: ignored a Ctrl+C sent to its console by a program it started")
			}
		}()
		stopOn = stopOn[1:]
	}
	a.ctx, a.stop = signal.NotifyContext(context.Background(), stopOn...)
	defer a.stop()
	if o.runnerMode {
		a.update.watch(a.stop)
	} else {
		// The hub runs nothing on its own computer: no Claude, git, gh,
		// project commands or terminals, and no working trees. Every way to
		// run one in this process refuses (localrun), behind the API
		// forwarding each project's work to the runners linked to it.
		localrun.Set(func() bool { return false })
	}

	a.buildServices()
	defer a.procs.StopAll()
	a.configureServer()
	if o.runnerMode {
		a.setupRunner()
	} else {
		a.setupHub()
		defer a.boards.StopAll() // before the store closes
	}
	a.wireOwners()
	a.startMCPListener()
	a.fixProjects()
	a.startWorkers()
	// On the way out (SIGTERM, Ctrl-C), before the store closes: running
	// tasks stop their Claude and test processes (each in a process group
	// of its own, which would outlive Dash and run beside the resumed task)
	// and stay in progress, and a merge in hand stays merging; both resume
	// at the next start.
	defer func() {
		a.stop()
		if !a.todos.Wait(shutdownWait) {
			slog.Warn("shutdown: tasks still stopping", "after", shutdownWait)
		}
		if !a.merges.Wait(shutdownWait) {
			slog.Warn("shutdown: the merge worker is still stopping", "after", shutdownWait)
		}
	}()
	if o.runnerMode {
		go a.merges.Remote.Run(a.ctx) // the hub fetches nothing: its projects' clones are on runners
	}
	a.configureChat()

	if o.runnerMode {
		statePath := runnerctl.StatePath(o.dataDir)
		defer os.Remove(statePath)
		if !a.connectHub(statePath) {
			return a.update // the tunnel ended
		}
	}
	a.serve()
	return a.update
}

// openState claims the data directory and opens the store, the accounts and
// sign-in.
func (a *app) openState() {
	o := a.o
	a.user, a.pass = os.Getenv("DASH_USERNAME"), os.Getenv("DASH_PASSWORD")
	if o.runnerMode && !o.addrSet && a.user == "" && a.pass == "" {
		// Nobody signs in to a runner without a listener of its own; the hub
		// reaches it through the tunnel.
		a.user, a.pass = "runner", rand.Text()
		a.madeUpUser = true
	}
	// A hub and a runner on one computer each have their own data directory.
	if o.runnerMode {
		if err := runnerctl.MigrateRunnerData(o.home, o.dataDir); err != nil {
			fatal("move the runner's registration", "err", err)
		}
	}
	if err := runnerctl.ClaimData(o.dataDir, o.mode); err != nil {
		fatal("data directory", "err", err)
	}
	if o.runnerMode {
		lockData(o.dataDir)
	}
	a.events = hub.New()
	a.storeEvents = &teePublisher{Publisher: a.events}
	st, err := store.Open(filepath.Join(o.dataDir, "dash.db"), a.storeEvents)
	if err != nil {
		fatal("open store", "err", err)
	}
	a.st = st
	a.events.ProjectOrg = st.ProjectOrg // dashboards get only their org's events
	// The first start makes DASH_USERNAME / DASH_PASSWORD the first user;
	// later starts keep that user's name and password in step with them.
	accounts := st.Accounts()
	accounts.Quiet = a.madeUpUser // not an account anyone set up or signs in with
	if err := accounts.Bootstrap(a.user, a.pass); err != nil {
		fatal("accounts", "err", err) // refuse to run open: Dash executes commands
	}
	a.authn = auth.New(st.Accounts())
	a.authn.Legacy(a.user, a.pass)
	a.authn.TrustProxy, hub.TrustProxy = o.trustProxy, o.trustProxy
	if a.authn.Lockout, err = lockoutConfig(o.loginPerIP, o.loginGlobal, o.loginWindow); err != nil {
		fatal("sign-in lockout", "err", err)
	}
	l, level := a.authn.Lockout, slog.LevelInfo
	if a.madeUpUser {
		level = slog.LevelDebug // nobody signs in to this runner
	}
	slog.Log(context.Background(), level, "sign-in lockout", "per_ip", l.PerIP, "global", l.Global, "window", l.Window)
	days, err := authLogDays(o.authLogDays)
	if err != nil {
		fatal("sign-in log", "err", err)
	}
	a.authn.AuditRetention = time.Duration(days) * 24 * time.Hour
	if err := a.authn.ImportSessions(filepath.Join(o.dataDir, "sessions.json")); err != nil {
		slog.Warn("import sessions.json", "err", err)
	}
}

// configureOrgDomain serves each organization on a subdomain of
// -org-domain (hub).
func (a *app) configureOrgDomain() {
	o := a.o
	if o.orgDomain == "" || o.runnerMode {
		return
	}
	d, err := orgdomain.New(o.orgDomain, orgdomain.ParseList(o.orgReserved), o.previewDomain)
	if err != nil {
		fatal("org subdomains", "err", err)
	}
	d.UseDefaults(o.publicURL)
	if u, err := url.Parse(o.publicURL); o.publicURL != "" && (err != nil || !strings.EqualFold(u.Hostname(), d.Base)) {
		slog.Warn("-public-url isn't on the org domain: it should be https://" + d.Base)
	}
	a.authn.Domains = d
	a.st.SlugReserved = d.Reserved
	hub.ForwardedHostOK = d.Under
	fixed, err := a.st.Accounts().FixSlugs(time.Now())
	if err != nil {
		fatal("org subdomains", "err", err)
	}
	for _, org := range fixed {
		slog.Warn("organization's slug couldn't be a subdomain; renamed", "org", org.Name, "slug", org.Slug)
	}
	slog.Info("org subdomains", "hosts", "<org>."+d.Base, "reserved", strings.Join(d.ReservedList(), ","))
}

// resolveProjectRoot picks where new projects are created when -projects
// isn't set.
func (a *app) resolveProjectRoot() {
	o := a.o
	if o.projectRoot == "" {
		o.projectRoot = filepath.Join(o.home, "dash-projects")
		if v := os.Getenv("DASH_PROJECTS"); v != "" {
			o.projectRoot = store.CleanPath(v)
		} else if c, err := tunnel.LoadCredentials(filepath.Join(o.dataDir, "runner.json")); o.runnerMode && err == nil && c.Projects != "" {
			o.projectRoot = c.Projects // from `dash runner setup --projects`
		}
	}
	// A new runner lists its projects directory before anything is in it.
	if o.runnerMode {
		if err := os.MkdirAll(o.projectRoot, 0o755); err != nil {
			slog.Warn("create the projects directory", "dir", o.projectRoot, "err", err)
		}
	}
}

// configureSecretKey loads the hub's secret key (DASH_SECRET_KEY, else
// <data>/secret.key, made on first start), which seals the secrets kept in
// the database (docs/security.md), and seals those still in plaintext. A
// runner has none: it keeps its few secrets as they are.
func (a *app) configureSecretKey() {
	o := a.o
	if o.runnerMode {
		return
	}
	key, err := auth.LoadSecretKey(os.Getenv("DASH_SECRET_KEY"), filepath.Join(o.dataDir, "secret.key"))
	if err == nil {
		err = a.authn.SetSecretKey(key)
	}
	var sealer *auth.Sealer
	if err == nil {
		sealer, err = auth.NewSealer(key)
	}
	if err != nil {
		fatal("secret key", "err", err)
	}
	a.st.SetSealer(sealer)
	n, bad, err := a.st.SealSecrets()
	if err != nil {
		fatal("encrypt the secrets in the database", "err", err)
	}
	if n > 0 {
		slog.Info("encrypted secrets stored in plaintext with the secret key", "count", n)
	}
	if bad > 0 {
		slog.Error("secrets in the database don't open with this secret key: was DASH_SECRET_KEY or secret.key changed? "+
			"Restore the old key, or enter those secrets again (docs/privacy.md#secrets-are-encrypted)", "count", bad)
	}
}

// configureGoogle sets up Sign in with Google (docs/users.md): the
// instance's client from the environment; orgs' own clients and one set in
// settings are sealed in the database with the secret key.
func (a *app) configureGoogle() {
	o, authn := a.o, a.authn
	if o.runnerMode {
		return
	}
	authn.PublicURL = o.publicURL
	authn.Google = auth.GoogleConfig{ClientID: os.Getenv("DASH_GOOGLE_CLIENT_ID"), ClientSecret: os.Getenv("DASH_GOOGLE_CLIENT_SECRET")}
	if (authn.Google.ClientID == "") != (authn.Google.ClientSecret == "") {
		fatal("DASH_GOOGLE_CLIENT_ID and DASH_GOOGLE_CLIENT_SECRET go together")
	}
	if authn.Google.ClientID != "" && o.publicURL != "" {
		slog.Info("google sign-in", "redirect_uri", strings.TrimRight(o.publicURL, "/")+auth.GoogleCallbackPath)
	} else if authn.Google.ClientID != "" {
		slog.Warn("google sign-in without -public-url: the redirect URI follows the host the browser used; set DASH_PUBLIC_URL to the one registered with Google")
	}
}

// configureOAuthTLS turns on remote MCP with -public-url and checks the TLS
// flags.
func (a *app) configureOAuthTLS() {
	o := a.o
	if o.publicURL != "" {
		var err error
		if a.oauth, err = auth.NewOAuth(a.authn, o.publicURL); err != nil {
			fatal("oauth", "err", err)
		}
		if err := a.oauth.ImportLegacy(filepath.Join(o.dataDir, "oauth.json")); err != nil {
			slog.Warn("import oauth.json", "err", err)
		}
		slog.Info("remote MCP enabled", "url", a.oauth.Resource())
	}
	a.useTLS = o.tlsCert != "" || o.tlsKey != ""
	if a.useTLS && (o.tlsCert == "" || o.tlsKey == "") {
		fatal("-tls-cert and -tls-key go together")
	}
	if !a.useTLS && !o.trustProxy && !isLoopback(o.addr) {
		slog.Warn("Dash is reachable from the network over plain HTTP: passwords and session cookies travel unencrypted. " +
			"Use -tls-cert/-tls-key, or keep -addr on 127.0.0.1 behind an HTTPS proxy with -trust-proxy.")
	}
}

// buildServices makes git and processes, the agents, the task queue and
// merges, scans and the API server, each step from what the one before made.
func (a *app) buildServices() {
	a.newGit()
	a.newAgents()
	a.newQueue()
	a.newScans()
	a.newAPIServer()
}

// newGit makes git, the process manager and live previews.
func (a *app) newGit() {
	o, st, events := a.o, a.st, a.events
	a.git = gitops.New(events)
	a.git.SignCommits = o.signCommits
	// Claude writes in these worktrees, perhaps as another user: Dash's git
	// there takes the git folder from the project's repository, not from
	// the worktree's .git file.
	a.git.WorktreeRoots = []string{filepath.Join(o.dataDir, "worktrees"), filepath.Join(o.dataDir, "scans", "worktrees")}
	a.git.RepoOf = func(id string) (string, bool) {
		p, err := st.GetProject(id)
		return p.Path, err == nil
	}
	a.procEvents = &teePublisher{Publisher: events}
	a.procs = runner.NewManager(a.procEvents)
	if err := a.procs.Keep(filepath.Join(o.dataDir, "processes.json")); err != nil {
		slog.Warn("read processes", "err", err)
	}
	a.previews = preview.New(a.procs, events, st, o.previewDomain)
	a.previews.TrustProxy, a.previews.Secure, a.previews.IdleAfter = o.trustProxy, a.authn.Secure, o.previewIdle
	a.previews.PublicURL = o.publicURL
	a.storeEvents.chain(a.previews.Observe) // a task leaving review stops its preview
	if a.previews.Domain != "" {
		slog.Info("live previews", "hosts", "<task>."+a.previews.Domain)
	}
}

// newAgents makes the usage tracker, the agent CLIs and the permission
// broker.
func (a *app) newAgents() {
	o, st, events := a.o, a.st, a.events
	a.tracker = usage.New(events)
	if err := a.tracker.Keep(filepath.Join(o.dataDir, "usage.json")); err != nil {
		slog.Warn("read usage.json", "err", err)
	}
	// A runner finds agent CLIs on the PATH, and in the folders they are
	// usually installed in, which a service's PATH may lack: no flag needs
	// to name them (localrun.AgentPath). DASH_AGENT_PATH=off keeps the
	// PATH as it is (tests that hide a CLI).
	if o.runnerMode && os.Getenv("DASH_AGENT_PATH") != "off" {
		if err := os.Setenv("PATH", localrun.AgentPath(os.Getenv("PATH"), o.home)); err != nil {
			slog.Warn("extend PATH", "err", err)
		}
	}
	// The agent CLIs that run tasks: each project's tasks and chat run on
	// its agent (agent.Set.For), and a runner reports them all to its hub.
	// Scans need per-tool rules (agent.ToolRuler), so they use Claude Code,
	// the default provider; short calls (titles) the first one signed in.
	a.agents = agent.NewSet(map[string]agent.Config{
		agent.DefaultProvider: {Bin: o.claudeBin, Args: strings.Fields(o.claudeArgs), Sandbox: o.sandbox()},
		agent.CodexProvider:   {Bin: o.codexBin, Args: strings.Fields(o.codexArgs), Sandbox: o.sandbox()},
		agent.GeminiProvider:  {Bin: o.geminiBin, Args: strings.Fields(o.geminiArgs), Sandbox: o.sandbox()},
		// Claude Code over ACP: another way to run Claude Code, for
		// comparison. The native provider above stays the default.
		agent.ClaudeACPProvider: {Bin: o.claudeACPBin, Args: strings.Fields(o.claudeACPArgs), Sandbox: o.sandbox()},
	})
	prov := a.agents.Get(agent.DefaultProvider)
	if prov == nil {
		fatal("agent provider", "err", agent.ErrUnknownProvider)
	}
	for _, p := range a.agents.All() {
		if r, ok := p.(agent.RateLimitReporter); ok {
			r.ReportRateLimits(a.tracker.Observe)
		}
	}
	a.agent = prov
	// What looks changed about the installed Claude Code CLI: checked on a
	// runner, shown in task logs and on the hub's Runners page (nil for a
	// provider that doesn't check its CLI: nothing to show).
	a.cli = agent.MonitorOf(prov)
	// A runner tells its hub of the requests of the hub's tasks (see reporter).
	a.permEvents = &teePublisher{Publisher: events}
	a.perms = perm.NewBroker(a.permEvents)
	a.perms.Saved = st
}

// newQueue makes the task log, the merge queue, the task engine and the
// short calls (titles, summaries).
func (a *app) newQueue() {
	o, st, events := a.o, a.st, a.events
	a.todoLog = &queue.TodoLog{Pub: events, Root: filepath.Join(o.dataDir, "logs"), MaxBytes: int64(max(o.logMaxMB, 0)) << 20}
	a.merges = queue.NewMergeQueue(st, a.git, events, a.todoLog, 1024)
	// DASH_PR_POLL: how often open pull requests are checked on GitHub
	// (default a minute), e.g. a few seconds for a demo.
	var err error
	if a.merges.PRPoll, err = envDuration("DASH_PR_POLL", a.merges.PRPoll, 0); err != nil {
		slog.Warn("checking pull requests at the default interval", "err", err)
	}
	a.merges.WorktreeRoot, a.merges.UploadRoot = filepath.Join(o.dataDir, "worktrees"), filepath.Join(o.dataDir, "uploads")
	if o.cleanupDays > 0 {
		a.merges.CleanupAfter, a.merges.CleanupEvery = time.Duration(o.cleanupDays)*24*time.Hour, 24*time.Hour
	}
	if sb := o.sandbox(); len(sb) > 0 && o.runnerMode {
		slog.Info("Claude runs tasks and scans in a sandbox", "command", strings.Join(sb, " "))
	}
	if o.runnerMode {
		setupTaskMemory(o.taskMemory)
		low := onOff("-low-priority", o.lowPriority, true)
		localrun.SetLowPriority(low)
		if !low {
			slog.Info("tasks' agents and test commands run at normal priority (-low-priority off)")
		}
	}
	a.todos = queue.NewTodoEngine(&queue.TodoEngine{
		Store:        st,
		Git:          a.git,
		Exec:         a.agent,
		Pub:          events,
		Log:          a.todoLog,
		Merges:       a.merges,
		Usage:        a.tracker,
		WorktreeRoot: a.merges.WorktreeRoot,
		MaxParallel:  o.parallel,
	})
	agents := a.agents
	a.todos.ExecFor = func(p model.Project) agent.Executor { return agents.For(p) }
	a.todos.AgentReady = func(name string) bool { return agent.Ready(agents.Get(name)) }
	// Before/after screenshots of finished tasks of web projects that turn
	// them on, taken where the tasks run; a deleted task's go with it. The
	// worktrees a stopped Dash left for the before side are removed.
	a.shots = &screenshot.Capturer{Root: filepath.Join(o.dataDir, "screenshots"), Git: a.git}
	_ = os.RemoveAll(filepath.Join(a.shots.Root, ".work"))
	a.todos.Screenshots = a.shots
	a.storeEvents.chain(a.shots.Observe)
	// Claude's short calls. Only a runner makes them: the hub has no tasks
	// of its own to summarise, and asks the caller's runner for titles and
	// clean-ups (Titler only says whether to name untitled tasks there).
	a.small = agent.Titler{Prompter: a.agents.Prompter(), Model: o.titleModel}
	if o.autoTitles && o.runnerMode {
		a.todos.Summarizer = a.small
	}
}

// newScans makes the scan runner and its scheduler, and the CI watcher.
func (a *app) newScans() {
	o, st, ctx := a.o, a.st, a.ctx
	// Scans read a throwaway checkout and file issues; their runs are
	// unattended, with their own read-only tools, not -claude-args.
	a.scans = &scan.Runner{
		Store: st, Git: a.git, Context: ctx,
		Exec:        a.agent,
		Root:        filepath.Join(o.dataDir, "scans"),
		RunTimeout:  o.scanTimeout,
		GitTools:    &scan.GitMCP{Pin: a.git.PinnedEnv},
		LogMaxBytes: -1, // -log-max-mb 0: no cap
		Sandboxed:   len(o.sandbox()) > 0,
	}
	// A hub's scan of a project that falls back to other agents may come
	// for another agent with tool rules (scan.Job.Agent).
	agents := a.agents
	a.scans.ExecFor = func(name string) agent.Executor {
		if p := agents.Get(name); p != nil {
			return p
		}
		return nil
	}
	if o.logMaxMB > 0 {
		a.scans.LogMaxBytes = int64(o.logMaxMB) << 20
	}
	// How often a scan waiting for a runner asks again (default 5s): only
	// dash's own end-to-end tests set it, so they don't wait seconds for it.
	var err error
	if a.scans.WaitEvery, err = envDuration("DASH_TEST_SCAN_WAIT_EVERY", a.scans.WaitEvery, 0); err != nil {
		slog.Warn("scans wait for a runner at the default interval", "err", err)
	}
	a.scans.Cleanup(ctx)
	a.scans.PruneLogs()
	a.scheduler = &scan.Scheduler{Store: st, Runner: a.scans, Usage: a.tracker}
	a.builds = &ci.Watcher{Store: st, Git: a.git, Pub: a.events, Kick: a.todos.Kick, Every: time.Minute}
}

// newAPIServer makes the API server from the services built before it.
func (a *app) newAPIServer() {
	o := a.o
	var titler interface {
		Title(ctx context.Context, prompt string) (string, error)
	}
	if o.autoTitles {
		titler = a.small
	}
	// Try sessions' worktrees (a runner's): none outlives Dash, so those a
	// stopped Dash left are removed (git forgets them at the next prune).
	tryRoot := filepath.Join(o.dataDir, "try")
	_ = os.RemoveAll(tryRoot)
	a.apiSrv = &api.Server{
		Store: a.st, Git: a.git, Hub: a.events, Todos: a.todos, Merges: a.merges, Procs: a.procs, Previews: a.previews,
		Auth:        a.authn,
		Perms:       a.perms,
		Board:       &mcptools.Tokens{},
		OAuth:       a.oauth,
		Usage:       a.tracker,
		Scans:       a.scans,
		Scheduler:   a.scheduler,
		Editor:      o.editor,
		UploadRoot:  a.merges.UploadRoot,
		Screenshots: a.shots,
		TryRoot:     tryRoot,
		DeployRoot:  filepath.Join(o.dataDir, "deploys"),
		CI:          a.builds,
		Peers:       &peer.Hub{Self: o.machine},
		Titler:      titler,
		ProjectRoot: o.projectRoot,
		Static:      web.Static,
		PublicURL:   strings.TrimRight(o.publicURL, "/"),
		Brand: branding.Config{
			Name: o.brandName, SourceURL: o.sourceURL,
			TermsURL: o.termsURL, PrivacyURL: o.privacyURL,
			TermsFile: o.termsFile, PrivacyFile: o.privacyFile,
			Contact: o.contactEmail, Logo: o.logo,
			Landing: o.landing, TeamPrice: o.teamPrice,
			IndividualPrice: o.individualPrice,
			PricingURL:      o.pricingURL,
		}.WithDefaults(),
	}
	// Live edits in running previews: a commit preview whose worktree has
	// some isn't stopped as idle (see preview.Manager.Edited).
	live := &liveedit.Manager{Git: a.git}
	a.apiSrv.Live = live
	a.previews.Edited = func(key string) bool { return live.Edited(context.Background(), api.TryLiveKey(key)) }
}

// configureServer checks monitoring, branding, email and the safety of an
// internet-facing Dash.
func (a *app) configureServer() {
	o, apiSrv, authn := a.o, a.apiSrv, a.authn
	// Monitoring: /healthz always; /metrics with a token on this listener,
	// and on -metrics-addr.
	a.metricsToken = os.Getenv("DASH_METRICS_TOKEN")
	if err := checkMetrics(o.metricsAddr, a.metricsToken); err != nil {
		fatal("metrics", "err", err)
	}
	apiSrv.MetricsToken = a.metricsToken
	apiSrv.RegisterMetrics(metrics.Default)
	if err := apiSrv.Brand.Check(); err != nil {
		fatal("branding", "err", err) // a broken link in every page's footer
	}
	if apiSrv.Brand.Landing && !o.runnerMode {
		slog.Info("landing page on", "name", apiSrv.Brand.Name)
	}
	if !o.runnerMode {
		configureMail(authn, o.signup, mail.Config{
			Host: o.smtpHost, Port: o.smtpPort, Username: o.smtpUser,
			Password: os.Getenv("DASH_SMTP_PASSWORD"), From: o.smtpFrom,
		}, o.publicURL)
		if missing := apiSrv.Brand.MissingLegal(); authn.SignupOpen() && len(missing) > 0 {
			slog.Warn("open signup on without terms, privacy policy or contact: publish them before others sign up (docs/privacy.md)",
				"missing", strings.Join(missing, ", "))
		}
	}
	// An internet-facing Dash refuses weak credentials and unsafe settings
	// (a runner without a listener of its own is reached only through its
	// hub's tunnel).
	a.exposed = exposure{
		PublicURL: o.publicURL, TrustProxy: o.trustProxy, Addr: o.addr,
		Username: a.user, Password: os.Getenv("DASH_PASSWORD"),
		SignupOpen: authn.SignupOpen(), MailOn: authn.MailOn(),
		AllowUnsafe: o.allowUnsafe,
	}
	if o.runnerMode && !o.addrSet {
		a.exposed = exposure{}
	}
	if err := checkExposure(a.exposed); err != nil {
		fatal("unsafe configuration", "err", err)
	}
	// It answers with HSTS and Secure cookies whatever the proxy says.
	authn.Public = a.exposed.Public()
}

// setupHub wires the hub: billing, notifications, external boards, and the
// runners it dispatches tasks to.
func (a *app) setupHub() {
	a.setupBilling()
	notifier := a.setupNotifications()
	a.setupMCPExt()
	a.startSummaries(notifier)
	a.apiSrv.ClaudeStatus, a.boards = a.startClaudeStatusAndBoards()
	a.apiSrv.Trackers = a.boards

	runners := a.newRunnersHub()
	// Tasks of projects linked to runners go to them; the hub only
	// coordinates.
	d := a.newDispatcher(runners)
	a.todos.Remote, a.apiSrv.Dispatch = d, d
	// While the hub doesn't run Claude, scans run their Claude part on
	// a runner linked to the project (the hub keeps the runs and issues).
	a.scans.Remote = d
	// A scan set to run early weighs the usage of its runners' accounts.
	a.scheduler.Spare = d.ScanSpare
	// The hub never runs Claude (the chat and short calls go to the
	// caller's runner, tasks of projects not linked to a runner wait,
	// saying one must be linked), nor anything else: a project's git,
	// files, releases and commands are forwarded to its runners,
	// GitHub's builds read with their gh. localrun refuses whatever
	// would still try to run here.
	a.builds.Git = api.RunnerGitHub{S: a.apiSrv}
	a.setupGitHubHooks()
	a.merges.CleanupEvery, a.merges.PRPoll = 0, 0 // the runners clean up and follow pull requests
	slog.Info("this hub runs nothing itself: tasks, scans, chats, git and project commands run on runners. Start `dash runner` on a computer with git and Claude Code (account menu → Runners → Add a runner)")
	warnUnlinked(a.st.ListProjects())
	d.Start()
	// Runners in maintenance update once the hub's tasks on them are done.
	go runners.RunUpdates(a.ctx, 5*time.Second, d.Working)
}

// setupBilling turns billing on when Stripe is configured, and has it hold
// tasks and scans of accounts that aren't paid up.
func (a *app) setupBilling() {
	o, apiSrv := a.o, a.apiSrv
	apiSrv.Billing = configureBilling(a.st.Accounts(), billing.Config{
		SecretKey:         o.stripeKey,
		WebhookSecret:     o.stripeWebhook,
		PriceID:           o.stripePrice,
		IndividualPriceID: o.stripeIndividual,
		IndividualPrice:   apiSrv.Brand.IndividualPrice,
		TrialDays:         o.trialDays,
		Grace:             o.billingGrace,
		PublicURL:         o.publicURL,
		TermsURL:          absURL(o.publicURL, apiSrv.Brand.TermsURL),
		PrivacyURL:        absURL(o.publicURL, apiSrv.Brand.PrivacyURL),
	})
	b := apiSrv.Billing
	if b == nil {
		return
	}
	if missing := apiSrv.Brand.MissingLegal(); len(missing) > 0 {
		slog.Warn("billing on without terms, privacy policy or contact: publish them before you take payments (docs/privacy.md)",
			"missing", strings.Join(missing, ", "))
	}
	a.authn.OnMembersChanged, a.authn.InviteNotice = b.MembersChanged, b.InviteNotice
	a.todos.Hold, a.scheduler.Hold = b.Hold, b.Hold
	todos := a.todos
	b.OnChange = func(int64) { todos.Kick() }
}

// setupNotifications starts the hub's notifier (outgoing webhooks, admin
// notifications and Web Push) on its events. Call it after setupBilling:
// billing being on makes the hub public to webhooks.
func (a *app) setupNotifications() *notify.Notifier {
	authn, apiSrv := a.authn, a.apiSrv
	// Outgoing notification webhooks; a runner's hub sends its own.
	// Strangers may create webhooks when billing is on or signup is
	// open, and anyone who takes over an account can on an
	// internet-facing hub: none of them may reach this hub's network by
	// default.
	public := apiSrv.Billing != nil || authn.SignupOpen() || a.exposed.Public()
	wp := a.o.webhookPrivate
	allowPrivate, err := webhookPrivateAllowed(wp, public)
	if err != nil {
		fatal("-webhook-private", "err", err)
	}
	if allowPrivate && a.exposed.Public() {
		slog.Warn("UNSAFE: notification webhooks of this internet-facing hub may reach private, loopback and link-local addresses " +
			"(-webhook-private=" + wp + "): whoever takes over an account can probe this hub's network")
	}
	if !allowPrivate {
		slog.Info("notification webhooks may not reach private addresses (-webhook-private=on allows them)")
	}
	notifier := a.newNotifier(allowPrivate)
	// Admin notifications: email too when SMTP is set up, and new
	// accounts from signup, invitations and Google sign-in.
	notifier.Mail, notifier.Brand = authn.Mailer(), apiSrv.Brand.Name
	authn.OnSignup = func(u store.User, org, via string) {
		notifier.Signup(notify.AccountRef{ID: u.ID, Username: u.Username, Email: u.Email, Org: org, Via: via})
	}
	a.events.Observe = notifier.Observe
	notifier.Start(a.ctx)
	apiSrv.Notify = notifier
	return notifier
}

// setupMCPExt runs users' remote MCP servers: the hub signs in to them and
// proxies its runners' calls, so their tokens stay here.
func (a *app) setupMCPExt() {
	mcpPrivate, err := webhookPrivateAllowed(a.o.mcpPrivate, true)
	if err != nil {
		fatal("-mcp-private", "err", err)
	}
	a.apiSrv.MCPExt = &mcpext.Manager{Store: a.st, AllowPrivate: mcpPrivate, Audit: a.authn.Audit}
	go a.apiSrv.MCPExt.Run(a.ctx)
}

// startSummaries sends users' daily or weekly summaries, by email (when SMTP
// is set up) and to their personal webhooks: sent from here, never by
// runners. Without the summaries' key they are off.
func (a *app) startSummaries(notifier *notify.Notifier) {
	key, err := a.st.NotifyKey(notify.NewSummaryKey)
	if err != nil {
		slog.Warn("summaries off: key", "err", err)
		return
	}
	k, err := notify.ParseSummaryKey(key)
	if err != nil {
		slog.Warn("summaries off: key", "err", err)
		return
	}
	a.apiSrv.Summaries = &notify.Summaries{Store: a.st, Notifier: notifier, Mail: a.authn.Mailer(), Key: k, Brand: a.apiSrv.Brand}
	go a.apiSrv.Summaries.Run(a.ctx)
}

// newRunnersHub makes the hub's side of its runners' tunnels, with the
// runners it knew from last time, and moves projects onto runner labels.
func (a *app) newRunnersHub() *tunnel.Hub {
	// Runners update themselves to the hub's release (none from source).
	runners := &tunnel.Hub{Pub: a.events, Taken: a.apiSrv.Peers.Taken, PreviewURL: a.previews.URLTemplate, Accounts: a.st.Accounts(), TrustProxy: a.o.trustProxy,
		Release: runnerctl.ReleaseVersion(buildinfo.Version)}
	a.apiSrv.Peers.Runners = runners
	a.previews.Remote = runners // runners' previews, served here
	if err := runners.Keep(filepath.Join(a.o.dataDir, "runners.json")); err != nil {
		slog.Warn("read runners", "err", err)
	}
	// Projects that named their runners run on labels now, and none on
	// the old label self-hosted.
	dispatch.MigrateRunnerLinks(a.st, runners)
	return runners
}

// setupGitHubHooks has GitHub tell a hub GitHub can reach of its projects'
// builds with a webhook on each repository, registered with a runner's gh;
// builds are then polled only as a safety net. Without a public URL, or where
// a webhook can't be registered, Dash polls as before.
func (a *app) setupGitHubHooks() {
	o := a.o
	if o.publicURL == "" {
		slog.Info("github webhooks off (no -public-url): builds are polled")
		return
	}
	hooks := &ci.Hooks{Store: a.st, API: api.RunnerGitHub{S: a.apiSrv}, PublicURL: o.publicURL, Watcher: a.builds}
	a.builds.Hooks, a.apiSrv.GitHubHooks = hooks, hooks
	a.storeEvents.chain(hooks.Observe)
	go hooks.Run(a.ctx)
	slog.Info("github webhooks on", "url", strings.TrimRight(o.publicURL, "/")+ci.HookPath)
}

// newNotifier makes the hub's notifier: outgoing webhooks (to private
// addresses only when allowPrivate), the actions in notifications, and Web
// Push when the hub has its VAPID key.
func (a *app) newNotifier(allowPrivate bool) *notify.Notifier {
	o, st, ctx, apiSrv, perms := a.o, a.st, a.ctx, a.apiSrv, a.perms
	notifier := &notify.Notifier{
		Store:        st,
		Origin:       linkOrigin(st, a.authn.Domains, o.publicURL, o.addr, a.useTLS),
		AllowPrivate: allowPrivate,
		Actions: notify.NewActions(func(id, decision, message string) error {
			err := perms.Decide(id, decision, message)
			if errors.Is(err, perm.ErrNotFound) && apiSrv.Dispatch != nil {
				// A request of a hub's task, waiting on its runner.
				dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()
				// Whoever holds the action's link: not the task's user for sure.
				err = apiSrv.DecideOnRunner(dctx, id, 0, dispatch.PermissionAnswer{Decision: decision, Message: message})
			}
			return err
		}),
	}
	// Web Push to the browsers that turned notifications on, signed
	// with the hub's VAPID key (made on first start, then kept).
	if key, err := st.PushVAPIDKey(notify.NewVAPIDPrivateKey); err != nil {
		slog.Warn("web push off: VAPID key", "err", err)
	} else if notifier.VAPID, err = notify.ParseVAPIDKey(key); err != nil {
		slog.Warn("web push off: VAPID key", "err", err)
	} else {
		notifier.Push = st
	}
	return notifier
}

// startClaudeStatusAndBoards starts following Claude's status page and
// syncing the projects whose board is an external tracker.
func (a *app) startClaudeStatusAndBoards() (*claudestatus.Service, *boardsync.Manager) {
	o, st, events, ctx := a.o, a.st, a.events, a.ctx
	// Claude's status page (status.claude.com): its webhooks, and reading
	// its API when a platform admin turns polling on.
	status := &claudestatus.Service{Store: st, Publish: func(s claudestatus.Status) {
		events.Publish(model.Event{Type: model.EvClaudeStatus, Data: s})
	}}
	go status.Run(ctx)

	// Projects whose board is an external tracker are synced with it, one
	// worker each; a runner's projects are its hub's.
	// Only dash's own end-to-end tests set it: a fake tracker to sync with.
	if v := os.Getenv("DASH_TEST_TRACKER"); v != "" {
		if err := registerTestTracker(v); err != nil {
			fatal("test tracker", "err", err)
		}
	}
	boards := &boardsync.Manager{Store: st, Kick: a.todos.Kick, PublicURL: o.publicURL}
	a.storeEvents.chain(boards.Observe)
	if err := boards.Start(ctx); err != nil {
		slog.Warn("board backends", "err", err)
	}
	return status, boards
}

// newDispatcher makes the dispatcher that sends tasks to runners and hears
// back from them, hooked to runners' events. The caller starts it.
func (a *app) newDispatcher(runners *tunnel.Hub) *dispatch.Dispatcher {
	o, st, events, todos, todoLog := a.o, a.st, a.events, a.todos, a.todoLog
	d := &dispatch.Dispatcher{Store: st, Fleet: runners, Grace: o.runnerGrace, Kick: todos.Kick, Note: todoLog.Line, Pub: events}
	// Runners do only their owner's work now, unless shared (an API key and
	// no subscription login): those from before are settled as they report.
	d.MigrateShared()
	d.Undo = func(t model.Todo, files []string) {
		nt, err := queue.UndoTodo(st, t, t.MergedCommit, files)
		if err != nil {
			todoLog.Line(t, "✖ revert: "+err.Error())
			return
		}
		todoLog.Line(t, "⚠ reverting on the runner conflicts with later work in "+strings.Join(files, ", ")+"; queued \""+nt.Title+"\" for Claude")
		todos.Kick()
	}
	runners.OnState, runners.OnRevoke, runners.OnReport = d.State, d.Revoked, d.Report
	d.OnPreviews = a.apiSrv.RunnerPreviews // its tasks' previews on runners, as the runners report them
	// "Follow weekly pace" is each Claude account's: the hub paces the
	// runners on one account as one budget, and tells each how.
	d.Pacer = &dispatch.Pacer{Runners: runners.ListBare}
	if err := d.Pacer.Keep(filepath.Join(o.dataDir, "pace.json")); err != nil {
		slog.Warn("read pace.json", "err", err)
	}
	runners.ReportReply = d.Reply
	return d
}

// setupRunner registers with the hub (or reads the registration) and tells
// it of this computer's tasks, pushes, processes and permission requests.
func (a *app) setupRunner() {
	o, st, events, ctx, apiSrv, merges := a.o, a.st, a.events, a.ctx, a.apiSrv, a.merges
	var err error
	if apiSrv.GitHubProtocol, err = gitops.ParseGitHubProtocol(o.githubProtocol); err != nil {
		slog.Error("runner: -github-protocol", "err", err)
		os.Exit(2)
	}
	credsPath := filepath.Join(o.dataDir, "runner.json")
	if a.runnerCreds, err = runnerCredentials(ctx, credsPath, o.hubServer, o.regCode, o.machine); err != nil {
		fatal("runner", "err", err)
	}
	creds := a.runnerCreds
	apiSrv.HubOrg = creds.OrgID // projects of other orgs are refused
	// The hub may run the general chat and Claude's short calls here for
	// this runner's owner only, with this computer's `claude` login.
	apiSrv.HubUser, apiSrv.Small, apiSrv.Refiner, apiSrv.Splitter = creds.UserID, a.small, a.small, a.small
	apiSrv.Agents = a.agents.Statuses
	apiSrv.ChatDir = filepath.Join(o.dataDir, "chat")
	apiSrv.ChatCommandTimeout = o.chatCommandTimeout
	apiSrv.SelfUpdate = a.update.Update // when the hub asks
	// The board tools of the hub's tasks and chats act on the hub's board.
	apiSrv.HubBoard = func(ctx context.Context, hubTodo, hubProject string, body []byte) (*http.Response, error) {
		return tunnel.Board(ctx, creds, hubTodo, hubProject, body)
	}
	// So do their calls to the hub user's remote MCP servers (the hub
	// keeps the tokens).
	apiSrv.HubExt = func(ctx context.Context, method, sub, hubTodo, hubProject string, hdr http.Header, body io.Reader) (*http.Response, error) {
		return tunnel.Ext(ctx, creds, method, sub, hubTodo, hubProject, hdr, body)
	}
	disks := a.newDiskMonitor(creds.Name)
	apiSrv.DiskRoom = disks.CanStart
	// Whether the hub has Take other members' tasks on for this runner, as
	// it last said.
	var hubShared atomic.Bool
	shared := a.newSharedWork(&hubShared)
	apiSrv.Shared, a.todos.Shared, merges.Shared = shared, shared, shared
	reporter := a.newReporter(creds, disks, &hubShared)
	disks.Changed = reporter.Nudge
	// The doctor's setup checks, now, hourly and on the hub's Check again;
	// every report carries the latest.
	doc := a.newDoctor(creds, disks)
	apiSrv.Doctor, reporter.Doctor = doc.Run, doc.Last
	go doc.Loop(ctx, reporter.Nudge)
	go disks.Run(ctx)
	a.reporter = reporter
	a.storeEvents.chain(reporter.Observe)
	// Claude's progress on the hub's tasks goes to the hub's board too, as
	// do its pushes (below) and its tasks' previews (the hub's board and
	// Previews sheet show them).
	toHub := &teePublisher{Publisher: events}
	toHub.chain(reporter.Observe)
	a.todoLog.Pub = toHub
	// Pushes to origin go to the hub, which tells the project's other
	// runners at once; and the hub hears which checkouts are behind.
	merges.OnPushed = func(p model.Project, branch, sha string) {
		if p.HubProjectID != "" {
			reporter.Pushed(dispatch.Push{HubProjectID: p.HubProjectID, Branch: branch, SHA: sha})
		}
	}
	merges.Remote.Pub = toHub
	a.previews.Pub = toHub
	reporter.Previews = a.previews.List
	reporter.Checkouts = func() []dispatch.CheckoutState {
		var out []dispatch.CheckoutState
		for _, rs := range merges.Remote.Behind() {
			if p, err := st.GetProject(rs.ProjectID); err == nil && p.HubProjectID != "" {
				out = append(out, dispatch.CheckoutState{HubProjectID: p.HubProjectID, Branch: rs.Branch,
					Behind: rs.Behind, Ahead: rs.Ahead, Stuck: rs.Stuck, DashOwned: p.DashOwnsCheckout()})
			}
		}
		return out
	}
	// …and when its processes start or end, so its dashboards list them again.
	a.procEvents.chain(reporter.Observe)
	// Claude's permission requests in the hub's tasks are answered on
	// the hub's board.
	perms := a.perms
	reporter.Perms = func() []perm.Request { return perms.Pending("") }
	a.permEvents.chain(reporter.Observe)
	go reporter.Run(ctx)
	// The hub hears of its agents' versions, logins and warnings at once.
	// Agent CLIs (Claude Code) update themselves: checked every hour.
	a.agents.Run(ctx, time.Hour, func(p agent.Provider) {
		for _, w := range agent.CheckerOf(p).CLIStatus().Warnings {
			slog.Warn("agent cli", "agent", p.Name(), "warning", w)
		}
		reporter.Nudge()
	})
}

// newDiskMonitor watches this computer's disk space: the hub hears of it
// with every report, warns when it runs low, and a runner too full starts
// no task. The thresholds, and the opt-in Go build cache limit, come from
// the hub. The caller runs it.
func (a *app) newDiskMonitor(name string) *disk.Monitor {
	todos, merges, procs := a.todos, a.merges, a.procs
	cacheDir, _ := os.UserCacheDir()
	return &disk.Monitor{
		Name: name,
		Targets: []disk.Target{{Label: "projects", Path: a.o.projectRoot},
			{Label: "worktrees", Path: a.merges.WorktreeRoot}, {Label: "cache", Path: cacheDir}},
		CacheDir: cacheDir,
		// Not under a running build: a task running or merging (its checks)
		// in this process now, a deploy, or a one-shot command. A stored status
		// alone doesn't count: a row left in progress or merging by a crash,
		// or merging while it waits on its pull request, has nothing running.
		Busy: func() bool {
			if len(todos.Live()) > 0 || len(merges.Live()) > 0 || (a.apiSrv != nil && a.apiSrv.Deploying()) {
				return true
			}
			return slices.ContainsFunc(procs.List(""), func(p model.Process) bool { return p.Running && p.Kind == model.ProcTask })
		},
	}
}

// newSharedWork runs other members' work: only while the hub's Take other
// members' tasks is on for this runner (hubShared) and Claude signs in with
// an API key alone; it then runs in a Claude config folder of its own, with
// the key only.
func (a *app) newSharedWork(hubShared *atomic.Bool) *queue.SharedWork {
	ctx, cli := a.ctx, a.cli
	return &queue.SharedWork{Dir: filepath.Join(a.o.dataDir, "shared-claude"), Check: func() error {
		if !hubShared.Load() {
			return errors.New("its hub doesn't have Take other members' tasks on for it")
		}
		auth := cli.Status().Auth
		if auth == nil { // not checked yet (it just started): ask now
			cctx, cancel := context.WithTimeout(ctx, time.Minute)
			cli.CheckAccount(cctx)
			cancel()
			auth = cli.Status().Auth
		}
		if why := auth.NotShared(); why != "" {
			return errors.New(why)
		}
		return nil
	}}
}

// newReporter tells the hub where its tasks are, and this computer's usage
// and disk space; the hub's answers set the pace, disks' settings and
// hubShared. The caller runs it.
func (a *app) newReporter(creds tunnel.Credentials, disks *disk.Monitor, hubShared *atomic.Bool) *dispatch.Reporter {
	o := a.o
	return &dispatch.Reporter{Store: a.st, Usage: a.tracker, Parallel: o.parallel, Terminals: true, Claude: a.cli, Agents: a.agents.Statuses, Disk: disks.Status, EnvFiles: a.apiSrv.EnvFiles,
		// As shellAllowed: the hub's "!" commands run only for a known owner,
		// in a chat that runs commands (agent.ReadOnlyChat).
		ChatCommands: creds.UserID != 0 && o.chatBackend == "claude-code" && o.chatTools == agent.ChatShell,
		Send: func(ctx context.Context, r dispatch.Report) error {
			var reply dispatch.Reply
			err := tunnel.ReportReply(ctx, creds, r, &reply)
			if errors.Is(err, tunnel.ErrRevoked) {
				return dispatch.ErrStop
			}
			// The hub paces this runner with the others on its Claude
			// account; an older hub doesn't say, and it paces itself.
			if err == nil && a.tracker.SetHubPace(reply.Pace) {
				a.todos.Kick()
			}
			if err == nil && reply.Disk != nil {
				disks.SetSettings(*reply.Disk)
			}
			if err == nil {
				hubShared.Store(reply.Shared != nil && *reply.Shared)
			}
			return err
		}}
}

// newDoctor checks this runner's setup (runnerctl.Doctor): what it needs,
// the features it would lose, and the tools of the hub's projects it serves.
func (a *app) newDoctor(creds tunnel.Credentials, disks *disk.Monitor) *runnerctl.Doctor {
	bin, _ := os.Executable()
	if p, err := filepath.EvalSymlinks(bin); err == nil {
		bin = p
	}
	data, _ := filepath.Abs(a.o.dataDir)
	return &runnerctl.Doctor{Server: creds.Server, ClaudeBin: a.o.claudeBin,
		Sandbox: strings.Join(a.o.sandbox(), " "), Bin: bin, Data: data, Service: runnerctl.UnderService(), Self: os.Getpid(),
		Disk: func() (disk.Status, disk.Settings) { return disks.Status(), disks.Settings() },
		Projects: func() []runnerctl.DoctorProject {
			var out []runnerctl.DoctorProject
			for _, p := range a.st.ListProjects() {
				if p.HubProjectID != "" {
					out = append(out, runnerctl.DoctorProject{ID: p.HubProjectID, Name: p.Name, TestCommand: p.TestCommand, RunCommand: p.RunCommand})
				}
			}
			return out
		}}
}

// wireOwners makes every per-run MCP token act as its task's (or chat's)
// user, in its org, and only while they belong to it.
func (a *app) wireOwners() {
	apiSrv := a.apiSrv
	a.todos.Owner = apiSrv.TaskOwner
	a.todos.Review = apiSrv.AutoReview // the auto-approve rules' review
	a.perms.Member = apiSrv.Member
	// Revoking a runner's token in Settings disconnects the runner.
	a.authn.OnRevoke = func(t store.Token) {
		if t.Kind == store.TokenRunner && apiSrv.Peers.Runners != nil {
			_ = apiSrv.Peers.Runners.Revoke(t.RunnerID)
		}
	}
	a.authn.OnLockdown = a.afterLockdown
}

// afterLockdown makes what keeps secrets in memory follow an incident
// response: the new VAPID key, the board backends' new credentials and
// webhook secrets, GitHub webhooks to register again, and no registration
// codes. (Revoked tokens went through OnRevoke.)
func (a *app) afterLockdown(res store.LockdownResult) {
	apiSrv := a.apiSrv
	if res.Steps.Sessions && apiSrv.Peers.Runners != nil {
		apiSrv.Peers.Runners.DropCodes()
	}
	if res.VAPID && apiSrv.Notify != nil {
		key, err := a.st.PushVAPIDKey(notify.NewVAPIDPrivateKey)
		var k *notify.VAPIDKey
		if err == nil {
			k, err = notify.ParseVAPIDKey(key)
		}
		if err != nil {
			slog.Warn("web push: the new VAPID key", "err", err)
		} else {
			apiSrv.Notify.SetVAPID(k)
		}
	}
	if a.boards != nil {
		for _, t := range res.Trackers {
			if err := a.boards.Reconfigure(t.ProjectID); err != nil {
				slog.Info("board backend after incident response", "project", t.ProjectID, "err", err)
			}
		}
	}
	if len(res.GitHubHooks) > 0 && apiSrv.GitHubHooks != nil {
		apiSrv.GitHubHooks.Kick()
	}
}

// startMCPListener serves Dash's MCP servers to Claude Code (permission
// prompts, the chat's task tools, the tasks' issue tools) on a loopback-only
// plain-HTTP listener, whatever -addr and TLS are set to.
func (a *app) startMCPListener() {
	mcp := http.NewServeMux()
	if a.o.askPerms {
		mcp.HandleFunc("/mcp/permissions", a.perms.ServeMCP)
	}
	mcp.Handle("/mcp/dash", a.apiSrv.BoardMCP())
	// Runs' calls to their user's remote MCP servers, with the same tokens.
	mcp.Handle(mcptools.ExtPath, a.apiSrv.ExtMCP())
	a.apiSrv.Board.Ext = a.apiSrv.ExtServers
	mcp.Handle("/mcp/scan-git", a.scans.GitTools)
	var err error
	if a.mcpURL, err = serveLoopback(a.ctx, mcp); err != nil {
		fatal("MCP listener", "err", err)
	}
	if a.o.askPerms {
		a.permURL = a.mcpURL
		a.todos.Perms, a.todos.BaseURL = a.perms, a.mcpURL
	}
	a.todos.Board, a.todos.BoardURL = a.apiSrv.Board, a.mcpURL
	a.scans.GitURL = strings.TrimRight(a.mcpURL, "/") + "/mcp/scan-git"
	// Once scans have their git tools, and before the scheduler's first
	// check: a scan Dash's last stop cut off starts over, and the
	// scheduler's catch-up then finds it running.
	a.scans.ResumeInterrupted()
	a.merges.Perms, a.merges.Kick = a.perms, a.todos.Kick
}

// fixProjects brings projects saved by older versions up to date.
func (a *app) fixProjects() {
	o, st, git, ctx := a.o, a.st, a.git, a.ctx
	// A runner finds its hub's projects by id: the clones made under
	// <projects>/hub/ before that stay where they are (with their worktrees
	// and task branches), marked once as the hub's.
	if o.runnerMode && a.apiSrv.ProjectRoot != "" {
		if names, err := st.BackfillHubCheckouts(api.LegacyHubClone(a.apiSrv.ProjectRoot)); err != nil {
			slog.Warn("hub projects under hub/", "err", err)
		} else if len(names) > 0 {
			slog.Info("the hub's projects under hub/ stay there, now found by id", "projects", names)
		}
		// The hub's clones Dash made in the projects root itself move into
		// their org's folder, <projects>/<org>/, once they are idle.
		a.apiSrv.MoveHubClones(ctx)
	}

	// Projects adopted with a default branch the repo doesn't have (e.g.
	// "main" in a master repo) get the repo's real main line. The hub has no
	// checkouts: a runner's clone finds origin's main line (see api's linkOn).
	if o.runnerMode {
		for _, p := range st.ListProjects() {
			if _, err := os.Stat(p.Path); err != nil || git.HasBranch(ctx, p.ID, p.Path, p.DefaultBranch) {
				continue
			}
			if b := git.MainBranch(ctx, p.ID, p.Path); b != "" {
				if _, err := st.UpdateProject(p.ID, func(p *model.Project) error { p.DefaultBranch = b; return nil }); err == nil {
					slog.Info("default branch fixed", "project", p.Name, "branch", b)
				}
			}
		}
	}

	// GitHub projects land work through pull requests, so GitHub's checks
	// run before it reaches the default branch, unless their user chose
	// otherwise; projects that can't open pull requests (no GitHub remote,
	// or no gh here) merge locally.
	if names, err := st.DefaultMergeModes(o.runnerMode && git.HasGh()); err != nil {
		slog.Warn("default merge modes", "err", err)
	} else if len(names) > 0 {
		slog.Info("projects switched to their default way of landing work (pull requests on GitHub, else merging)", "projects", names)
	}
}

// startWorkers starts backups, CI, scans, previews, tasks and merges.
func (a *app) startWorkers() {
	o, ctx := a.o, a.ctx
	if dir := o.backupDir; dir != "" {
		every, keep, err := backupSchedule(o.backupEvery, o.backupKeep)
		if err != nil {
			fatal("backups", "err", err)
		}
		if !filepath.IsAbs(dir) {
			dir = filepath.Join(o.dataDir, dir)
		}
		slog.Info("scheduled backups", "dir", dir, "every", every, "keep", keep)
		// A hub tells its platform admins how they go (a runner has no
		// notifier).
		var report func(string, error)
		if n := a.apiSrv.Notify; n != nil {
			report = n.BackupResult
		}
		go store.ScheduleBackups(ctx, filepath.Join(o.dataDir, "dash.db"), dir, every, keep, report)
	}
	go a.builds.Run(ctx)
	if o.scanSchedules {
		go a.scheduler.Run(ctx)
	}
	go a.previews.Run(ctx)
	go a.todos.Run(ctx)
	a.merges.Resume()
	go a.merges.Run(ctx) // one merge worker per project
	// Conflicts between tasks' branches, found before the merge queue meets them.
	conflicts := queue.NewConflictWatch(&queue.ConflictWatch{Store: a.st, Git: a.git, Log: a.todoLog})
	a.storeEvents.chain(conflicts.Observe)
	go conflicts.Run(ctx)
	// Goals' coordinators wake on their tasks' events.
	a.storeEvents.chain(a.apiSrv.ObserveGoals)
	a.apiSrv.StartGoals(ctx)
	// Viewed files of tasks in review clear when a rework changes them.
	a.storeEvents.chain(a.apiSrv.ObserveReviews)
	a.apiSrv.StartReviews(ctx)
	// Projects that clear merged tasks daily lose yesterday's on a new day.
	a.apiSrv.StartClearMerged(ctx)
	// Deploys a restart cut short, and the queued ones; then merges trigger
	// the environments that deploy on merge.
	a.apiSrv.StartDeploys(ctx)
	a.storeEvents.chain(a.apiSrv.ObserveDeploys)
	// A planning card moves to In progress when its linked task is queued.
	a.storeEvents.chain(a.apiSrv.ObservePlanning)
}

// configureChat picks the chat backend. The chat runs on runners only: the
// hub relays it to the caller's.
func (a *app) configureChat() {
	o := a.o
	switch chat := o.chatBackend; {
	case !o.runnerMode:
	case chat == "claude-code":
		if o.chatTools != agent.ChatReadOnly && o.chatTools != agent.ChatShell {
			fatal("unknown -chat-tools", "value", o.chatTools)
		}
		if o.chatTools == agent.ChatShell && !o.askPerms {
			slog.Warn("-chat-tools shell without -permission-prompts: the chat can only use tools allowed with -chat-allow")
		}
		cfg := agent.ChatConfig{
			Dir: o.home, Tools: o.chatTools, AllowedTools: o.chatAllow,
			Perms: a.perms, PermURL: a.permURL, Board: a.apiSrv.Board, BoardURL: a.mcpURL,
		}
		a.apiSrv.Chat = a.agent.Chat(cfg)
		// A project's chats (its own, its tasks', its goals') run on its
		// agent; the general chat on the default one.
		chats := map[string]agent.Chatter{agent.DefaultProvider: a.apiSrv.Chat}
		for _, p := range a.agents.All() {
			if _, ok := chats[p.Name()]; !ok {
				chats[p.Name()] = p.Chat(cfg)
			}
		}
		a.apiSrv.ChatFor = func(p model.Project) agent.Chatter { return chats[p.AgentName()] }
	case chat == "api":
		a.apiSrv.Chat = agent.NewChat()
	default:
		fatal("unknown -chat backend", "value", o.chatBackend)
	}
}

// connectHub keeps a runner connected to its hub, writing its state to
// statePath for `dash runner status`. Without a listener of its own (no
// -addr) it serves only the tunnel, returning false once that ends;
// otherwise the tunnel runs in the background and it returns true.
func (a *app) connectHub(statePath string) bool {
	ctx := a.ctx
	offline := offlineWatch(a.o.offlineGrace, a.todos)
	watch := func(connected bool) {
		offline(connected)
		st := runnerctl.State{PID: os.Getpid(), Version: buildinfo.Version, Connected: connected, Since: time.Now()}
		if err := runnerctl.WriteState(statePath, st); err != nil {
			slog.Warn("write runner state", "err", err)
		}
	}
	watch(false) // tasks resumed at startup count as offline until the hub answers
	onState := func(connected bool) {
		watch(connected)
		if connected {
			a.update.connected() // an updated binary passed its trial
			a.reporter.Nudge()   // tell the hub what happened while it couldn't hear
			// Catch up on what the other runners pushed meanwhile.
			go a.merges.Remote.FetchAll(ctx)
		}
	}
	creds := a.runnerCreds
	client := &tunnel.Client{Creds: creds, Handler: a.apiSrv.RunnerRoutes(), OnState: onState, Version: buildinfo.Version, Previews: a.previews, OnPreviewURL: func(t string) { a.previews.SetHub(t, creds.Name) },
		Hardware: detectHardware(ctx)}
	if !a.o.addrSet {
		if err := client.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("runner", "err", err)
			os.Remove(statePath)
			if errors.Is(err, tunnel.ErrRevoked) {
				os.Exit(runnerctl.ExitRevoked) // the service doesn't restart it
			}
			os.Exit(1)
		}
		return false
	}
	go func() {
		if err := client.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("runner", "err", err)
			a.stop()
		}
	}()
	return true
}

// serve starts the metrics listener and serves the dashboard and API on
// -addr until Dash is stopped.
func (a *app) serve() {
	o, ctx := a.o, a.ctx
	if o.metricsAddr != "" {
		if err := serveOps(ctx, o.metricsAddr, a.apiSrv.OpsHandler(a.metricsToken)); err != nil {
			fatal("metrics listener", "err", err)
		}
		slog.Info("metrics listening", "url", "http://"+o.metricsAddr+"/metrics", "token", a.metricsToken != "")
	} else if a.metricsToken != "" {
		slog.Info("metrics on /metrics, for callers with DASH_METRICS_TOKEN")
	}

	srv := &http.Server{
		Addr:              o.addr,
		Handler:           a.apiSrv.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	shutDown := make(chan struct{})
	go func() {
		defer close(shutDown)
		<-ctx.Done()
		slog.Info("shutting down", "reason", context.Cause(ctx))
		// Requests in flight (an approval, a runner's report) finish;
		// runners' tunnels drop and they reconnect to the next hub.
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	scheme := "http"
	if a.useTLS {
		scheme = "https"
	}
	slog.Info("dash listening", "url", scheme+"://"+o.addr, "data", o.dataDir)
	var err error
	if a.useTLS {
		err = srv.ServeTLS(a.ln, o.tlsCert, o.tlsKey)
	} else {
		err = srv.Serve(a.ln)
	}
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		fatal("server", "err", err)
	}
	<-shutDown // Serve returns at once; Shutdown waits for the requests
}

// listen binds addr (-addr), or exits with what to do when it can't.
func listen(addr string) net.Listener {
	ln, err := net.Listen("tcp", addr)
	if err == nil {
		return ln
	}
	if addrInUse(err) {
		port := addr
		if _, p, splitErr := net.SplitHostPort(addr); splitErr == nil {
			port = p
		}
		fatal("port "+port+" is in use: is another Dash running? Choose another with -addr", "err", err)
	}
	fatal("listen", "addr", addr, "err", err)
	return nil
}

// addrInUse reports whether err is a bind to an address something else
// already listens on. Windows reports WSAEADDRINUSE, which isn't
// syscall.EADDRINUSE there, so its message is matched too.
func addrInUse(err error) bool {
	if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "address already in use") || strings.Contains(msg, "Only one usage of each socket address")
}

// hardwareWait is how long a runner's connect waits for its hardware to be
// found (detectHardware): it connects without it after that.
const hardwareWait = 20 * time.Second

// detectHardware starts finding this computer's hardware (hardware.Detect)
// and returns what tunnel.Client.Hardware calls on each connect: it waits
// for the first finding, up to hardwareWait, and is nil if it isn't done.
func detectHardware(ctx context.Context) func() *model.Hardware {
	done := make(chan struct{})
	var hw *model.Hardware
	go func() {
		defer close(done)
		hw = hardware.Detect(ctx)
		slog.Info("runner: hardware", "cores", hw.Cores, "mem_bytes", hw.MemBytes, "gpus", len(hw.GPUs), "labels", strings.Join(model.HardwareLabels(hw), ", "))
	}()
	return func() *model.Hardware {
		select {
		case <-done:
			return hw
		case <-time.After(hardwareWait):
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}

// setupTaskMemory puts the runner's task runs in cgroups with the memory
// limit spec (-task-memory), where the system allows it (memlimit.Setup
// logs whether it does). A spec it can't read is the default, logged.
func setupTaskMemory(spec string) {
	sp, err := memlimit.Parse(spec)
	if err != nil {
		slog.Error("using the default task memory limit", "default", memlimit.Default, "err", err)
		sp, _ = memlimit.Parse("")
	}
	_, _ = memlimit.Setup(sp)
}
