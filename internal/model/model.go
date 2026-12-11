// Package model holds Dash's core domain types. It has no dependencies on
// other Dash packages so every layer can import it.
package model

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/klahr/dash/internal/textutil"
)

// TodoStatus is the lifecycle state of a Todo.
//
//	Draft ──enqueue──▶ Queued ──worker──▶ InProgress ──done──▶ Review
//	  ▲                  ▲                    │                  │  │
//	  └──────cancel──────┴──────rework────────┼──────────────────┘  │approve
//	                                          ▼                     ▼
//	                                        Failed ◀──conflict── Merging ──▶ Merged
//
// In "pr" mode a finished task goes through Merging (its pull request is
// opened) to Review, where it waits on GitHub: merged there it is Merged,
// closed there Failed.
type TodoStatus string

const (
	StatusDraft      TodoStatus = "draft"
	StatusQueued     TodoStatus = "queued"
	StatusInProgress TodoStatus = "in_progress"
	StatusReview     TodoStatus = "review"
	StatusMerging    TodoStatus = "merging" // approved, waiting in / being processed by the merge queue
	StatusMerged     TodoStatus = "merged"
	StatusFailed     TodoStatus = "failed"
)

var transitions = map[TodoStatus][]TodoStatus{
	StatusDraft:      {StatusQueued},
	StatusQueued:     {StatusDraft, StatusInProgress, StatusReview, StatusMerging, StatusMerged, StatusFailed}, // → review…failed: a hub's task its runner finished while the hub had it queued
	StatusInProgress: {StatusReview, StatusFailed, StatusQueued, StatusMerging, StatusMerged},                  // → merging: auto-merge after a conflict fix; → merged: closed with no changes
	StatusReview:     {StatusMerging, StatusQueued, StatusDraft, StatusMerged, StatusFailed},                   // → merged/failed: its PR was merged/closed on GitHub
	StatusMerging:    {StatusMerged, StatusFailed, StatusReview, StatusQueued},                                 // → queued: conflict sent back to Claude
	StatusFailed:     {StatusQueued, StatusDraft, StatusReview, StatusMerged, StatusMerging},
	StatusMerged:     {},
}

// CanTransition reports whether a Todo may move from one status to another.
func CanTransition(from, to TodoStatus) bool {
	for _, s := range transitions[from] {
		if s == to {
			return true
		}
	}
	return false
}

// Project is a local Git repository managed by Dash. Path is the user's own
// checkout: Dash merges in a checkout of its own and only moves Path's files
// along when it has DefaultBranch checked out. All AI work happens in worktrees.
type Project struct {
	ID string `json:"id"`
	// OrgID is the organization the project belongs to; its todos, issues,
	// scans and chats belong there with it. Set when it is created, never
	// changed.
	OrgID         int64  `json:"org_id,omitempty"`
	Name          string `json:"name"`
	Path          string `json:"path"`
	DefaultBranch string `json:"default_branch"`
	// WorkBranch is the branch tasks currently start from and land on, when
	// it isn't DefaultBranch (picked with the branch switcher); empty means
	// DefaultBranch. See Base.
	WorkBranch string `json:"work_branch,omitempty"`
	RemoteURL  string `json:"remote_url,omitempty"`
	// CloneURL, on a hub's project, is the URL its runners clone, as it is
	// (a remote that isn't GitHub's, a deploy key's SSH alias). Empty, they
	// clone RemoteURL, a GitHub repository over the runner's own
	// -github-protocol. It is a URL only: never credentials.
	CloneURL string `json:"clone_url,omitempty"`
	AutoPush bool   `json:"auto_push"` // push DefaultBranch after every merge
	// AutoApprove: finished todos that meet AutoApproveRules skip review
	// and merge (see EvaluateAutoApprove). In "pr" mode their pull requests
	// merge without an approving review on GitHub.
	AutoApprove bool `json:"auto_approve"`
	// AutoApproveRules are AutoApprove's conditions (nil: the defaults).
	// AutoApproveChanged is when AutoApprove or them last changed (see
	// SetAutoApprove): a task running then isn't approved on its own.
	AutoApproveRules   *AutoApproveRules `json:"auto_approve_rules,omitempty"`
	AutoApproveChanged *time.Time        `json:"auto_approve_changed,omitempty"`
	// CloseNoChanges: finished todos that change no files skip review and
	// are closed (Merged with NoChanges), Claude's answer in their chat.
	CloseNoChanges bool `json:"close_no_changes"`
	// ClearMergedZone, when set, clears the board each day: once a new
	// day starts in this IANA time zone (e.g. "Europe/Stockholm"), merged
	// tasks last updated before it are deleted (see api.StartClearMerged).
	// Empty: merged tasks stay until deleted by hand.
	ClearMergedZone string `json:"clear_merged_zone,omitempty"`
	RunCommand      string `json:"run_command,omitempty"`  // e.g. "npm run dev" — gets $PORT
	TestCommand     string `json:"test_command,omitempty"` // e.g. "go test ./..."
	// TestTimeoutMinutes is how long one run of TestCommand may take before
	// Dash stops it and counts it as failed; 0 means the default (see
	// TestTimeout). A busy runner can need more than the default.
	TestTimeoutMinutes int `json:"test_timeout_minutes,omitempty"`
	// Environments are where the project is deployed, and how (see
	// deploy.go). Each deploy to one is a Deploy record.
	Environments []Environment `json:"environments,omitempty"`
	// DeployCommand and DeployRunsOn are the single deploy command (and
	// the runner labels it ran on) of a project from before environments.
	// They are only read: the store moves them into an environment named
	// DefaultEnvironment (MigrateDeploy), and so does a runner linked by
	// an older hub.
	DeployCommand string   `json:"deploy_command,omitempty"`
	DeployRunsOn  []string `json:"deploy_runs_on,omitempty"`
	// PreviewKind is how a task in review is previewed: PreviewWeb ("" too)
	// runs RunCommand and proxies its port; PreviewTerminal opens a terminal
	// in the task's worktree (for CLI tools, which open no port), running
	// PreviewCommand, or a plain shell when that is empty.
	PreviewKind string `json:"preview_kind,omitempty"`
	// PreviewCommand runs in the worktree of a terminal preview, with
	// ./.dash-bin on PATH and $DASH_BIN set to it, e.g.
	// "go build -o ./.dash-bin/tool . && exec $SHELL".
	PreviewCommand string `json:"preview_command,omitempty"`
	// CommitPreviews lets History preview the app at a commit: run_command
	// in a throwaway worktree on a runner (a web Try session). nil means
	// on. An old commit shares the runner's dev database and copied files
	// (.env), so a project can turn it off. See CommitPreviewsOn.
	CommitPreviews *bool `json:"commit_previews,omitempty"`
	// LiveEditModel is the model live edits in its previews run on
	// ("": a small, fast one, haiku). LiveEditRestart starts the preview's
	// server again after each live edit, for an app without hot reload.
	LiveEditModel   string `json:"live_edit_model,omitempty"`
	LiveEditRestart bool   `json:"live_edit_restart,omitempty"`
	// Screenshots are its before/after screenshots of finished tasks (nil: off).
	Screenshots *ScreenshotSettings `json:"screenshots,omitempty"`
	// SetupCommand runs once in every new worktree before Claude starts,
	// e.g. "npm ci". CopyFiles are copied from the main checkout first
	// (untracked files such as ".env" that worktrees don't get from git).
	SetupCommand string   `json:"setup_command,omitempty"`
	CopyFiles    []string `json:"copy_files,omitempty"`
	// AllowedTools run without a permission prompt in every todo, e.g. "Bash"
	// or "WebFetch". "Always allow" on a prompt adds to it.
	AllowedTools []string `json:"allowed_tools,omitempty"`
	// ChatPermissionMode is passed as --permission-mode to the project's chats
	// in shell mode: "" (ask for everything not allowed), ChatModeAuto or
	// ChatModeAcceptEdits. What the mode doesn't approve still asks the user.
	ChatPermissionMode string `json:"chat_permission_mode,omitempty"`
	// ReviewPrompt is what the task chat's Review button asks Claude; empty
	// means the web UI's default.
	ReviewPrompt string `json:"review_prompt,omitempty"`
	// TaskInstructions are extra instructions for Claude in every task of
	// the project (on this Dash or a runner), passed with
	// --append-system-prompt. Stored by Dash, unlike the repo's CLAUDE.md.
	TaskInstructions string `json:"task_instructions,omitempty"`
	// MaxAutoFixes is how many times Dash sends failing tests or merge
	// conflicts back to Claude on its own before asking a human.
	MaxAutoFixes int `json:"max_auto_fixes"`
	// MergeMode is how finished work lands: "pr" (push the branch and open
	// a GitHub pull request as soon as Claude finishes; it is reviewed on
	// GitHub and merged by a person, there or with Merge pull request in
	// Dash; Dash marks the todo merged when the PR is) or "local"
	// (approved in Dash, then squashed
	// onto the default branch, then push if AutoPush; on runners always
	// pushed, see LandsOnOrigin). Unless the user chose (MergeModeSet), it
	// is DefaultMergeMode: pull requests for GitHub projects.
	MergeMode string `json:"merge_mode,omitempty"`
	// MergeModeSet records that a user changed MergeMode themselves, so
	// the default (see store.DefaultMergeModes) leaves their choice alone.
	MergeModeSet bool `json:"merge_mode_set,omitempty"`
	// MergeMethod is how Merge pull request in Dash merges a task's pull
	// request on GitHub: "squash", "merge" (a merge commit) or "rebase";
	// "" uses the repository's default (gitops.DefaultMergeMethod).
	MergeMethod string `json:"merge_method,omitempty"`
	// MergeBatch is how many approved tasks the merge queue may test
	// together, in one run of TestCommand, and then land one squashed
	// commit each (0 or 1: one at a time). Only direct merges batch, not
	// pull requests; a runner takes its hub's. See MergeBatchSize.
	MergeBatch int `json:"merge_batch,omitempty"`
	// MergeTests is how the merge queue runs TestCommand before a task
	// lands: MergeTestsFull ("") as before review, or MergeTestsShort, with
	// ShortChecksEnv set so the command can skip its slow parts (a task's
	// own run before review is always full). See ShortMergeTests.
	MergeTests string `json:"merge_tests,omitempty"`
	// Limits for one Claude run; 0 means the default. Time spent waiting
	// for a human to answer a permission prompt doesn't count.
	MaxRunMinutes int `json:"max_run_minutes,omitempty"`
	MaxTurns      int `json:"max_turns,omitempty"`
	// MaxParallel is the most of the project's tasks in progress at once,
	// wherever they run (here or on its runners); 0 means no limit of its
	// own. The others stay queued until one finishes. A task whose checks
	// run after its Claude session (Todo.Checking) doesn't count.
	MaxParallel int `json:"max_parallel,omitempty"`
	// MaxPerRunner is the most of the project's tasks one runner has in
	// progress at once; 0 means no cap of its own (each runner's own
	// limit). It keeps one slow runner from taking every place MaxParallel
	// leaves while another runner sits idle.
	MaxPerRunner int `json:"max_per_runner,omitempty"`
	// PreferWait is how many minutes a task with Prefers labels waits for
	// a free runner that has them, unless it says otherwise (0:
	// DefaultPreferWait). See Todo.Prefers.
	PreferWait int `json:"prefer_wait,omitempty"`
	// Spending are the project's spending caps (nil: none; see spending.go),
	// and SpendHold, set by the queue, the cap that holds its tasks back now.
	Spending  *Spending  `json:"spending,omitempty"`
	SpendHold *SpendHold `json:"spend_hold,omitempty"`
	// SyncError is set while the default branch can't be synced with or
	// pushed to origin (e.g. it diverged); cleared on the next success.
	SyncError string `json:"sync_error,omitempty"`
	// Color is an optional "#rrggbb" the UI marks the project with, so it's
	// clear at a glance which one is open.
	Color string `json:"color,omitempty"`
	// ColorButtons gives the web UI's buttons, links and highlights the
	// project's Color too, not only its top bar, dot and icon (nil means
	// on). See UsesColorForButtons.
	ColorButtons *bool `json:"color_buttons,omitempty"`
	// Icon is an optional image upload ("<upload id>/<name>") shown in place
	// of the project's initial; served at /api/uploads/<Icon>.
	Icon string `json:"icon,omitempty"`
	// InvestigateCI queues a todo for Claude when a GitHub Actions build on
	// the default branch fails (nil means on). CIHandledRun is the newest
	// run already looked at, so a failure is only investigated once.
	InvestigateCI *bool `json:"investigate_ci,omitempty"`
	CIHandledRun  int64 `json:"ci_handled_run,omitempty"`
	// DraftPRs drafts a task on the Board for each new open pull request
	// on GitHub that Dash didn't open itself: DraftPRsDeps (Dependabot and
	// Renovate), DraftPRsPeople (contributions by people) or DraftPRsBoth;
	// "" is off. PRsDrafted are the numbers of the open pull requests
	// already drafted (or looked at), so each is drafted once.
	DraftPRs   string `json:"draft_prs,omitempty"`
	PRsDrafted []int  `json:"prs_drafted,omitempty"`
	// CIBy is the member who last turned InvestigateCI on (0: nobody did,
	// it is on by default). AddedBy is the member who added the project (0:
	// unknown, added before Dash recorded it). Dash's own tasks in the
	// project run for one of them (see store.Store.DashWorkFor).
	CIBy      int64     `json:"ci_by,omitempty"`
	AddedBy   int64     `json:"added_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	// TagFormat names release tags: X, Y and Z stand for the major, minor
	// and patch version, anything else is kept, e.g. "vX.Y.Z". Empty means
	// "X.Y.Z" (see internal/release).
	TagFormat string `json:"tag_format,omitempty"`
	// Paused holds the project's tasks back: none starts while it is set,
	// and pausing stops the ones running here (see queue.PauseProject).
	// PausedTodos are the tasks the pause paused, which resuming the
	// project resumes; a task paused on its own stays paused.
	Paused      bool     `json:"paused,omitempty"`
	PausedTodos []string `json:"paused_todos,omitempty"`

	// RunsOn are, on a hub, the runner labels (see labels.go) this
	// project's tasks run on: they go to the runners (`dash runner`) of its
	// org that have every one of them, never to runners named here. Empty:
	// it runs on no runner. A project on runners needs a git remote: each
	// runner keeps its own clone and lands approved work through a pull
	// request ("pr", the default on GitHub), or by squashing it onto the
	// default branch there and pushing it to origin ("local"); the hub
	// never merges in a checkout of its own.
	RunsOn []string `json:"runs_on,omitempty"`
	// Agent is the agent provider its tasks run on, e.g. "claude" (""
	// is DefaultAgent, Claude Code). On a hub its tasks go only to runners
	// that have that agent's label too (RunnerLabels, AgentLabels).
	Agent string `json:"agent,omitempty"`
	// AgentFallback are the agents its tasks fall back to, in order, when
	// no runner has Agent ready (AgentOrder, CleanAgentFallback). Empty:
	// none, and a task waits for a runner with Agent.
	AgentFallback []string `json:"agent_fallback,omitempty"`
	// LegacyRunners are the ids of the runners a hub's project was linked
	// to before projects ran on labels; the hub turns them into labels when
	// it starts (dispatch.MigrateRunnerLinks) and clears them.
	LegacyRunners []string `json:"runners,omitempty"`
	// CommandsBy says, on a hub, who last set each of the project's shell
	// commands, by kind (CommandKinds). A runner runs a command only if it
	// is approved for it (CommandApproved). A kind not in it predates
	// this record and counts as approved.
	CommandsBy map[string]CommandSetter `json:"commands_by,omitempty"`
	// HeldCommands are, on a runner, the hub project's commands it must
	// not run (the hub sends them empty), by kind, each with why: they
	// were set by a member who is neither an org admin nor this runner's
	// owner. The step that would run one fails with that message.
	HeldCommands map[string]string `json:"held_commands,omitempty"`
	// HubProjectID is set on a runner for its clone of a hub's project
	// linked to it: the hub's id for that project. The runner takes tasks
	// for linked projects only, found by this id (never by where they are).
	HubProjectID string `json:"hub_project_id,omitempty"`
	// HubCheckout is how the runner came by the checkout of a hub's
	// project: HubCloned (it cloned it into its projects folder),
	// HubAdopted (a clone of the same remote was already there; its owner
	// may also work in it by hand) or HubLegacy (cloned under
	// <projects>/hub/ before hub projects were found by id).
	HubCheckout string `json:"hub_checkout,omitempty"`
	// HubOrgFolder is, on a runner, the folder under its projects root
	// that its hub's clones of this project's org go in (dispatch.Link's
	// OrgFolder, or org-<id> from older hubs), as of the hub's last link.
	// A clone made before clones went there is moved into it once idle
	// (see api.MoveHubClones).
	HubOrgFolder string `json:"hub_org_folder,omitempty"`
	// LocalOnly marks a runner's own project made as a new repository with
	// no remote (the hub's Add project → Local only), for throwaway work:
	// deleting the project deletes its folder too.
	LocalOnly bool `json:"local_only,omitempty"`

	// Machine is the computer the project lives on; filled in by clients
	// that show several computers in one dashboard, never stored.
	Machine string `json:"machine,omitempty"`
}

// Base is the branch tasks start from and land on: WorkBranch when one is
// picked, else DefaultBranch.
func (p Project) Base() string {
	if p.WorkBranch != "" {
		return p.WorkBranch
	}
	return p.DefaultBranch
}

// OnWorkBranch reports whether tasks land on a branch other than the default one.
func (p Project) OnWorkBranch() bool { return p.Base() != p.DefaultBranch }

// For returns p as seen by a todo: one that started on another branch
// (before the branch was switched) keeps landing on the branch it started
// from. A worktree from before branches could be switched is on DefaultBranch.
func (p Project) For(t Todo) Project {
	if t.Worktree != nil {
		p.WorkBranch = t.Worktree.BaseBranch
	}
	return p
}

// OnRunners reports whether the project's tasks run on runners rather than
// on this Dash: it runs on runner labels.
func (p Project) OnRunners() bool { return len(p.RunsOn) > 0 }

// InvestigatesCI reports whether failed builds get a todo automatically.
func (p Project) InvestigatesCI() bool { return p.InvestigateCI == nil || *p.InvestigateCI }

// Project.DraftPRs values: which pull requests on GitHub get a draft task.
const (
	DraftPRsOff    = ""
	DraftPRsDeps   = "deps"   // dependency updates: Dependabot, Renovate
	DraftPRsPeople = "people" // contributions by people
	DraftPRsBoth   = "both"
)

// CleanDraftPRs is v if it is a DraftPRs value, else DraftPRsOff.
func CleanDraftPRs(v string) string {
	switch v {
	case DraftPRsDeps, DraftPRsPeople, DraftPRsBoth:
		return v
	}
	return DraftPRsOff
}

// UsesColorForButtons says whether the web UI's buttons and highlights take
// the project's Color (ColorButtons, on unless turned off).
func (p Project) UsesColorForButtons() bool { return p.ColorButtons == nil || *p.ColorButtons }

// CommitPreviewsOn reports whether History may preview the app at a commit
// (CommitPreviews, on unless turned off).
func (p Project) CommitPreviewsOn() bool { return p.CommitPreviews == nil || *p.CommitPreviews }

// SplitIcon splits a Project.Icon into the upload's ID and its file name;
// ok is false for no icon or one not in that form.
func SplitIcon(icon string) (uploadID, name string, ok bool) {
	return strings.Cut(icon, "/")
}

const (
	DefaultMaxAutoFixes  = 2
	DefaultMaxRunMinutes = 60
	// DefaultTestTimeoutMinutes is a run of the Test command's time limit
	// when Project.TestTimeoutMinutes is 0, and WindowsTestTimeoutMinutes
	// is that on Windows; MaxTestTimeoutMinutes bounds it. Tests that start
	// many processes (git, servers, browsers) run several times slower on
	// Windows, and slower again while other tasks run their tests beside
	// them: a suite that takes 7 minutes alone took over 20 there.
	DefaultTestTimeoutMinutes = 20
	WindowsTestTimeoutMinutes = 40
	MaxTestTimeoutMinutes     = 24 * 60
	// DefaultMaxParallel is a new project's Project.MaxParallel.
	DefaultMaxParallel = 5
	// MaxProjectParallel bounds Project.MaxParallel and Project.MaxPerRunner.
	MaxProjectParallel = 64
	DefaultMaxTurns    = 200

	MergeLocal = "local"
	MergePR    = "pr"

	// MaxMergeBatch bounds Project.MergeBatch.
	MaxMergeBatch = 10

	ChatModeAuto        = "auto"
	ChatModeAcceptEdits = "acceptEdits"
)

// UsesPR reports whether approved todos are landed through GitHub pull requests.
func (p Project) UsesPR() bool { return p.MergeMode == MergePR }

// DefaultMergeMode is how p lands work when its user didn't choose: through
// pull requests when its remote is on GitHub and gh can open them, else
// "local". gh is whether this Dash has gh; for a project on runners it
// doesn't matter here, as the runners land the work (a runner without gh
// merges instead, see dispatch.Link.MergeModeSet).
func (p Project) DefaultMergeMode(gh bool) string {
	if IsGitHub(p.RemoteURL) && (gh || p.OnRunners()) {
		return MergePR
	}
	return MergeLocal
}

// IsGitHub reports whether remote is a repository on GitHub.
func IsGitHub(remote string) bool {
	r := strings.ToLower(strings.TrimSpace(remote))
	if i := strings.Index(r, "://"); i >= 0 {
		r = r[i+3:]
	}
	if i := strings.IndexByte(r, '@'); i >= 0 && i < strings.IndexByte(r+"/", '/') {
		r = r[i+1:]
	}
	host, _, _ := strings.Cut(r, "/")
	host, _, _ = strings.Cut(host, ":")
	return host == "github.com" || strings.HasSuffix(host, ".github.com")
}

// IsGitHubWebURL reports whether u is an https:// page on GitHub (a pull
// request, a check, a workflow run, a release), the only links a runner may
// report: a runner isn't trusted, and a link it reports is shown on the
// hub's dashboard, where it must not lead back into the hub itself.
func IsGitHubWebURL(u string) bool {
	x, err := url.Parse(u)
	if err != nil || x.Scheme != "https" || x.User != nil || x.Opaque != "" {
		return false
	}
	host := strings.ToLower(x.Hostname())
	return x.Port() == "" && (host == "github.com" || strings.HasSuffix(host, ".github.com"))
}

// GitHubWebURL is u if it is a page on GitHub (see IsGitHubWebURL), else "".
func GitHubWebURL(u string) string {
	if IsGitHubWebURL(u) {
		return u
	}
	return ""
}

// SyncsRemote reports whether the default branch is kept in step with origin
// before merging: whenever Dash pushes it or opens pull requests against it.
func (p Project) SyncsRemote() bool {
	return p.RemoteURL != "" && (p.AutoPush || p.UsesPR() || p.Shared())
}

// Shared reports whether the project's work is shared through origin by
// several Dashes: a hub's project with runners, or a runner's clone of one.
func (p Project) Shared() bool { return p.OnRunners() || p.HubProjectID != "" }

// How a runner came by its checkout of a hub's project (HubCheckout).
const (
	HubCloned  = "cloned"
	HubAdopted = "adopted"
	HubLegacy  = "legacy"
)

// GuardsCheckout reports whether landing work must wait while the
// project's folder has uncommitted changes to tracked files, not only ones
// the landing would overwrite: a runner's checkout of a hub's project,
// which its owner may be working in by hand (see queue.MergeQueue.land).
func (p Project) GuardsCheckout() bool { return p.LinkedFromHub() }

// LinkedFromHub reports whether p is a runner's checkout of its hub's
// project: the hub linked it (HubProjectID) and the runner placed or
// adopted it in its projects folder (HubCheckout). The hub reaches only
// those, by their HubProjectID.
func (p Project) LinkedFromHub() bool { return p.HubProjectID != "" && p.HubCheckout != "" }

// DashOwnsCheckout reports whether nobody but Dash works in p's folder: a
// runner's checkout of a hub's project that the runner cloned itself
// (HubCloned, HubLegacy). Dash keeps it in step with origin whatever is in
// the way, saving that first (see queue.RemoteSync); an adopted clone and
// anyone's own project only move when nothing local is in the way.
func (p Project) DashOwnsCheckout() bool {
	return p.HubProjectID != "" && (p.HubCheckout == HubCloned || p.HubCheckout == HubLegacy)
}

// LandsOnOrigin reports whether a merge counts only once it is pushed: a
// shared project in "local" mode squashes onto the default branch and
// pushes it, and when origin moved meanwhile merges again on top of it.
// Nobody else would ever see a commit that stayed in one runner's clone.
func (p Project) LandsOnOrigin() bool { return p.RemoteURL != "" && !p.UsesPR() && p.Shared() }

// Project.MergeTests values.
const (
	MergeTestsFull  = ""
	MergeTestsShort = "short"
)

// ShortChecksEnv is set in the environment of a short run of TestCommand
// (Project.MergeTests): Dash's own scripts/check.sh then runs
// `go test -short` and skips staticcheck.
const ShortChecksEnv = "DASH_CHECK_SHORT=1"

// ShortMergeTests reports whether the merge queue runs TestCommand short.
func (p Project) ShortMergeTests() bool { return p.MergeTests == MergeTestsShort }

// CleanMergeTests is v as a Project.MergeTests value: anything but
// MergeTestsShort is MergeTestsFull.
func CleanMergeTests(v string) string {
	if strings.TrimSpace(strings.ToLower(v)) == MergeTestsShort {
		return MergeTestsShort
	}
	return MergeTestsFull
}

// MergeBatchSize is how many approved tasks the merge queue tests together
// here: MergeBatch, but 1 (one at a time) for pull requests, which GitHub
// merges. A project shared with runners batches too: the batch is pushed to
// origin in one push (see LandsOnOrigin).
func (p Project) MergeBatchSize() int {
	if p.UsesPR() || p.MergeBatch <= 1 {
		return 1
	}
	return min(p.MergeBatch, MaxMergeBatch)
}

// RunMinutes is the time limit for one Claude run.
func (p Project) RunMinutes() int {
	if p.MaxRunMinutes > 0 {
		return p.MaxRunMinutes
	}
	return DefaultMaxRunMinutes
}

// TestTimeout is the time limit for one run of the Test command on this
// machine (the default depends on the OS the tests run on).
func (p Project) TestTimeout() time.Duration {
	return p.testTimeout(runtime.GOOS)
}

func (p Project) testTimeout(goos string) time.Duration {
	m := p.TestTimeoutMinutes
	if m <= 0 {
		m = DefaultTestTimeoutMinutes
		if goos == "windows" {
			m = WindowsTestTimeoutMinutes
		}
	}
	return time.Duration(min(m, MaxTestTimeoutMinutes)) * time.Minute
}

// TurnLimit is the --max-turns for one Claude run.
func (p Project) TurnLimit() int {
	if p.MaxTurns > 0 {
		return p.MaxTurns
	}
	return DefaultMaxTurns
}

// Worktree is the isolated checkout a Todo is executed in.
type Worktree struct {
	Name       string `json:"name"`        // e.g. "todo-3f9a1c"
	Path       string `json:"path"`        // absolute path on disk
	Branch     string `json:"branch"`      // e.g. "dash/todo-3f9a1c"
	BaseCommit string `json:"base_commit"` // BaseBranch HEAD when created
	// BaseBranch is the project's Base when the worktree was made: the
	// branch the todo is compared with and lands on. Empty in worktrees made
	// before branches could be switched (the default branch).
	BaseBranch string `json:"base_branch,omitempty"`
}

// DeletedUser is the CreatedBy of tasks and chat messages whose author's
// account was deleted. It is no user's id, so such a task never runs as
// anyone (a CreatedBy of 0 would act as the env account), and an id the
// database hands to a later account never makes them its author.
const DeletedUser int64 = -1

// Todo is a unit of AI work.
type Todo struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	// CreatedBy is the user who created the task (0: Dash itself, from
	// before users, or made on a runner by its hub; DeletedUser: an
	// account that was deleted since). Its runs act as them.
	CreatedBy int64 `json:"created_by,omitempty"`
	// RunBy is, on a hub, the user who started the task's latest run:
	// queued it, sent it back with feedback, retried or resumed it, or
	// changed what it gives Claude (store.startsRun) (0: its creator, or
	// Dash itself). For a task Dash made (CreatedBy 0) that nobody started,
	// the hub sets it to the member the task's work is for (store.Store.DashWorkFor), so one of
	// their runners takes it; CreatedBy stays 0, and the task still reads as
	// made by Dash. A run is for its creator and for them (WorkFor).
	RunBy int64 `json:"run_by,omitempty"`
	// EditedBy is, on a hub, the member who changed what the task gives
	// Claude (store.startsRun) while it wasn't queued, when they aren't one
	// of its owners (WorkFor), and nobody started a run of it since
	// (DeletedUser: more than one member did). It doesn't change whose the
	// task is; when Dash itself starts a run of it (a tracker card moved to
	// queued, changes asked for on its PR), they become its RunBy, so their
	// text never runs on the owner's own runner without the owner starting
	// it (store.Store.UpdateTodo). A run a person starts clears it.
	EditedBy int64  `json:"edited_by,omitempty"`
	Title    string `json:"title"`
	Prompt   string `json:"prompt"`
	// Tags are short labels on the task ("backend", "bug", "scan:security"),
	// in the order they were added (see CleanTags). A draft made from a
	// reported issue gets its type, severity and source.
	Tags []string `json:"tags,omitempty"`
	// Finding is what the task knows about the issues it was made from (a
	// scan's findings, report_issue, issues added by hand): their
	// fingerprints, severity, place and report counts (nil: none).
	Finding *Finding `json:"finding,omitempty"`
	// Priority orders the queue: prioritised todos run first, lower before
	// higher, then every unprioritised (nil) one, oldest first. Ties are
	// broken by CreatedAt. 0 is a real priority, not "unset".
	Priority *int `json:"priority"`
	// DependsOn are ids of other todos in the same project that must be
	// merged before this one starts: its worktree branches from the default
	// branch then, so it builds on their code. Until then it waits queued.
	DependsOn []string `json:"depends_on"`
	// BuildsOn is the id of an earlier task in the same project this one
	// follows up: its first run forks that task's Claude session (claude
	// --resume --fork-session), so Claude starts out knowing what it
	// explored, instead of exploring the code again. Like DependsOn, it
	// waits queued until that task is finished (see Finished).
	BuildsOn string `json:"builds_on,omitempty"`
	// GoalID is the goal whose coordinator made the task (empty: none).
	// Its events (entered review, failed, merged) wake that coordinator.
	GoalID string `json:"goal_id,omitempty"`
	// Kind is what sort of task it is: "" a task Claude works on, or
	// KindParent, a parent that groups tasks on the Board and never runs.
	Kind string `json:"kind,omitempty"`
	// ParentID is the parent task (Kind KindParent) the task is grouped
	// under on the Board (empty: none). It is separate from GoalID: a
	// goal's tasks may have a parent too. One level only: a parent has no
	// parent. See parent.go.
	ParentID string `json:"parent_id,omitempty"`
	// GoalNote is the coordinator's short review note on the task's
	// changes, for the Changes tab (empty: none).
	GoalNote *GoalNote `json:"goal_note,omitempty"`
	// Model is the Claude model the task runs on (claude --model): an alias
	// such as "opus", "sonnet" or "haiku", or a full model id. Empty: Dash's
	// default (-claude-args, else Claude Code's own default).
	Model    string     `json:"model,omitempty"`
	Status   TodoStatus `json:"status"`
	Worktree *Worktree  `json:"worktree,omitempty"`
	// Feedback holds notes for Claude: reviewer rework notes and automatic
	// ones (failing tests, merge conflicts). FeedbackSent counts how many
	// Claude has already seen, so a resumed session only gets the new ones.
	Feedback     []string `json:"feedback,omitempty"`
	FeedbackSent int      `json:"feedback_sent,omitempty"`
	// Comments are the reviewer's draft comments on lines of the task's
	// diff (Changes), kept until Rework sends them as one feedback note
	// (agent.ReviewNote), which then stays in Feedback, or they're discarded.
	Comments []ReviewComment `json:"comments,omitempty"`
	// ReviewFiles are the files of the task's diff (Changes) as review
	// progress counts them, read at diff version ReviewKey (see
	// ReviewKeyOf); Viewed are the files reviewers have marked viewed. A
	// mark only counts while its hash is its file's (SetReviewFiles drops
	// the others), so a rework that changes a file clears its mark.
	ReviewFiles []DiffFile   `json:"review_files,omitempty"`
	ReviewKey   string       `json:"review_key,omitempty"`
	Viewed      []ViewedFile `json:"viewed,omitempty"`
	// ReviewHead is the head of the task's branch as Review shows it (after
	// its latest run, or an edit made in review), and ReviewBase that
	// commit's merge base with the branch it lands on. Set where the
	// worktree is (on a runner for its tasks; empty on the hub).
	ReviewHead string `json:"review_head,omitempty"`
	ReviewBase string `json:"review_base,omitempty"`
	// Reviews are the task's reviews that sent it back to Claude, oldest
	// first (EndReview): back in Review, Changes shows what changed since
	// the last one.
	Reviews []ReviewRound `json:"reviews,omitempty"`
	// Agent is the agent provider its latest run went to, e.g. "codex"
	// ("": not run yet, or run before Dash said). It is the project's
	// agent, or one of its fallbacks (Project.AgentFallback). See RunWith.
	Agent string `json:"agent,omitempty"`
	// SessionID is Claude Code's session for this todo; later runs resume it.
	SessionID string `json:"session_id,omitempty"`
	// LastSessionID is the latest SessionID, kept when cleanup or a fresh
	// start clears SessionID, so a later task can still build on it.
	LastSessionID string  `json:"last_session_id,omitempty"`
	Checks        *Checks `json:"checks,omitempty"` // latest test run
	AutoFixes     int     `json:"auto_fixes,omitempty"`
	// MergeMain asks the next run to merge the default branch into the
	// worktree first (set when a merge conflicted). AutoMerge sends the todo
	// straight back to the merge queue once it is fixed and tests pass,
	// since a human already approved it.
	MergeMain bool `json:"merge_main,omitempty"`
	AutoMerge bool `json:"auto_merge,omitempty"`
	// HadConflict: the task's branch once conflicted with the branch it
	// lands on, so it is never approved on its own (EvaluateAutoApprove).
	HadConflict bool `json:"had_conflict,omitempty"`
	// AutoApproval is what the project's auto-approve rules made of the
	// task when it last finished (nil: they weren't on).
	AutoApproval *AutoApproval `json:"auto_approval,omitempty"`
	// SentBack is why the merge queue last returned the todo to Claude
	// (a conflict or failing tests), shown on the card while it is fixed.
	SentBack string `json:"sent_back,omitempty"`
	// Conflicts are the other tasks in progress, in review or merging (and
	// the default branch) the task's branch would conflict with if merged,
	// as git merge-tree found (see queue.ConflictWatch). ConflictNoted
	// holds the ids of the tasks ahead of it in the merge queue Claude has
	// had a note about, so a conflict is noted once.
	Conflicts     []Conflict `json:"conflicts,omitempty"`
	ConflictNoted []string   `json:"conflict_noted,omitempty"`
	// Links are the times the task met other tasks: conflicts found, conflict
	// notes given or received, active_work calls (see Link), newest last.
	Links []Link `json:"links,omitempty"`
	// Paused holds a queued todo back from the dispatcher. Pausing a running
	// todo stops Claude and requeues it paused, keeping its worktree and
	// session so resuming continues where it stopped.
	Paused bool `json:"paused,omitempty"`
	// StartNow lets a queued todo start while the queue waits for the
	// weekly pace, or while it waits for a task naming the same files to go
	// first (see queue.overlapWait); a usage limit, a paused queue, its
	// dependencies and the free lanes still hold it back. It is used up
	// when the run starts, which sets StartedNow for that run.
	StartNow   bool `json:"start_now,omitempty"`
	StartedNow bool `json:"started_now,omitempty"`
	// Reviewing is set while Claude reviews the todo from its chat; its
	// status can't change until the review finishes.
	Reviewing bool `json:"reviewing,omitempty"`
	// Size of the change against the default branch, after the latest run.
	DiffFiles int `json:"diff_files,omitempty"`
	DiffAdd   int `json:"diff_add,omitempty"`
	DiffDel   int `json:"diff_del,omitempty"`
	// NoChanges is set when Claude's latest run left the branch with no
	// changes against the default branch (an answer, an investigation, "it
	// already works"). In Review such a task is closed rather than approved;
	// once Merged it was closed with no commit (MergedCommit is empty).
	NoChanges bool    `json:"no_changes,omitempty"`
	CostUSD   float64 `json:"cost_usd,omitempty"` // API-equivalent cost reported by Claude Code
	Runs      int     `json:"runs,omitempty"`
	// CapUSD is the task's own spending cap, in place of its project's
	// Spending.TaskUSD (0: the project's); Retry raises it after the task
	// was stopped at its cap (RaiseTaskCap). CapHit is the cap its latest
	// run was stopped at (0: it wasn't), and CapWarned the cap it was
	// warned about at 80% (so each cap warns once).
	CapUSD    float64 `json:"cap_usd,omitempty"`
	CapHit    float64 `json:"cap_hit,omitempty"`
	CapWarned float64 `json:"cap_warned,omitempty"`
	// RunStats has one record per Claude run, oldest first: its kind,
	// tokens, turns and cost. Tasks from before it was kept have none.
	RunStats []TodoRun `json:"run_stats,omitempty"`
	// Summary is one sentence on what Claude did, from its latest run.
	Summary string `json:"summary,omitempty"`
	// Attachments are files (usually screenshots) given to Claude with the task.
	Attachments []Attachment `json:"attachments,omitempty"`
	// Screenshots are before/after pictures of the pages its latest run changed (nil: none).
	Screenshots *ScreenshotSet `json:"screenshots,omitempty"`
	// Edits are file changes made in the web editor. The first run commits
	// them in the worktree instead of running Claude and sets EditsApplied;
	// later runs (rework, failing tests) are Claude's as usual.
	Edits        []FileEdit `json:"edits,omitempty"`
	EditsApplied bool       `json:"edits_applied,omitempty"`
	// LiveCommit is a commit live edits in a commit preview made (on the
	// runner RunOn names, rebased onto the default branch there): the
	// task's first run starts its branch at it instead of running Claude,
	// and sets EditsApplied. LiveConflicts are the files whose rebase
	// conflicted: the commit has them with conflict markers.
	LiveCommit    string   `json:"live_commit,omitempty"`
	LiveConflicts []string `json:"live_conflicts,omitempty"`
	// MergedCommit is the commit that landed the todo on the default branch.
	MergedCommit string       `json:"merged_commit,omitempty"`
	PR           *PullRequest `json:"pr,omitempty"`     // in "pr" merge mode
	Revert       *Revert      `json:"revert,omitempty"` // set once a merged todo is reverted
	// RevertConflict lists the files a revert of the todo conflicted in, on
	// a runner, so its hub queues a task for Claude to undo it by hand.
	RevertConflict []string `json:"revert_conflict,omitempty"`
	CIRun          int64    `json:"ci_run,omitempty"` // the failed GitHub Actions run this todo investigates
	Error          string   `json:"error,omitempty"`

	// Runner is the id of the runner a hub sent the todo to (empty: it
	// runs here), and RemoteID the runner's id for its copy. Worktree,
	// summary, checks, PR, diff size, merged commit and revert are then the
	// runner's, as it reports them; Worktree.Path is empty, the files being on the runner.
	Runner   string `json:"runner,omitempty"`
	RemoteID string `json:"remote_id,omitempty"`
	// RunnerRev is, on a hub, the runner's Rev of its copy that the hub has
	// applied or that the runner acknowledged a change of the hub's at
	// (approve, send back, stop): a report of the task with a lower Rev was
	// built before that and is ignored, so a stale report doesn't move the
	// task back. 0: none known (an older runner sends no Rev).
	RunnerRev int64 `json:"runner_rev,omitempty"`
	// RunOn is, on a hub, the id of the one runner of the project the task
	// must run on (empty: any of them, the least busy). It waits queued
	// while that runner can't take it.
	RunOn string `json:"run_on,omitempty"`
	// RunOnNote says which runner Dash set the task's RunOn back to Any
	// from, and why: its owners (WorkFor) changed and that runner doesn't
	// do their work (see store.Store.SetRunOnCheck). Cleared when someone
	// picks its runner again.
	RunOnNote string `json:"run_on_note,omitempty"`
	// Prefers are, on a hub, runner labels the task would rather run on
	// ("gpu", "cpu:16+"): it goes only to a free runner that has all of
	// them until it has waited PreferWaitFor since QueuedAt, then to any
	// runner that may take it. Start now drops them for that run. Unlike
	// the project's RunsOn and RunOn, they never hold it back for good.
	Prefers []string `json:"prefers,omitempty"`
	// PreferWait is how many minutes the task waits for a runner with its
	// Prefers (0: its project's Project.PreferWait).
	PreferWait int `json:"prefer_wait,omitempty"`
	// QueuedAt is when the task was last queued (nil: before it was kept).
	QueuedAt *time.Time `json:"queued_at,omitempty"`
	// RunByPicked: RunBy is set only because a member picked the task's
	// runner while nobody owned it (see the api package's runOn), so
	// picking Any again gives it back to no one. Cleared as soon as
	// anything else changes RunBy or CreatedBy, or the task leaves Drafts.
	RunByPicked bool `json:"run_by_picked,omitempty"`
	// Waiting is why a queued todo isn't starting, e.g. all of its
	// project's runners are offline.
	Waiting string `json:"waiting,omitempty"`
	// MergeStep is where a merging todo is in its project's merge queue
	// (nil: not known, or not merging). The store clears it when the todo
	// leaves Merging.
	MergeStep *MergeStep `json:"merge_step,omitempty"`
	// Resumable: a todo that failed on a runner still has its worktree and
	// Claude session there, so queueing it again continues where it was.
	Resumable bool `json:"resumable,omitempty"`
	// Rejoin: a hub's queued todo whose runner said it is still running it
	// (back after the hub had lost touch with it). It waits only to be sent
	// back to that runner, and that runner's news that it reached review,
	// merging, merged or failed still counts. Cleared when it leaves Queued.
	Rejoin bool `json:"rejoin,omitempty"`
	// Checking: an in-progress todo whose Claude session has ended and
	// whose checks (the project's Test command) Dash runs now. It doesn't
	// take one of its project's MaxParallel places; it still counts toward
	// its computer's own limit (-parallel), which keeps checks from
	// overloading it. Cleared when it leaves InProgress.
	Checking bool `json:"checking,omitempty"`
	// Retry: a queued todo whose checks failed with a fix left: it waits
	// for a place in its project (MaxParallel) like any queued task, then
	// continues in its worktree and Claude session with the checks' output
	// as a note. On a runner, a hub's task (with HubRetries) waits for its
	// hub to send it again, as the hub holds the project's limit across
	// runners. Cleared when it leaves Queued.
	Retry bool `json:"retry,omitempty"`
	// HubTodoID is set on a runner for a todo its hub sent: the hub's id
	// for it. HubNotes counts the hub's feedback notes already added.
	// HubRetries: its hub queues a retry after failed checks (Retry) and
	// sends the task back when its project has a place; with an older hub,
	// the runner sends the output back to Claude at once.
	HubTodoID  string `json:"hub_todo_id,omitempty"`
	HubNotes   int    `json:"hub_notes,omitempty"`
	HubRetries bool   `json:"hub_retries,omitempty"`
	// SharedWork is set on a runner for a hub's task it runs for another
	// member than its owner: Claude and the project's commands run with
	// the runner's API key only, never its owner's login
	// (claudecli.SharedEnv). It stays set: the task's Claude session is in
	// the shared config folder.
	SharedWork bool `json:"shared_work,omitempty"`

	// ExternalRef is the card standing for the todo in its project's
	// external tracker (nil: none, e.g. a project on Dash's own board). The
	// tracker owns the todo's intent (title, prompt, priority, dependencies,
	// status column); everything else here stays Dash's (internal/tracker).
	ExternalRef *ExternalRef `json:"external_ref,omitempty"`

	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	// Rev is the todo's revision: the store raises it on every write of the
	// todo (NextRev), so of two copies the one with the higher Rev is newer.
	// The board keeps the newer copy by it, and a runner reports it with the
	// hub's tasks (dispatch.TaskState.Rev). It is seeded from the clock in
	// microseconds (exact in a browser's numbers) and stored with the todo,
	// so it keeps rising across restarts and when a task is made again.
	Rev int64 `json:"rev,omitempty"`
}

// NextRev is the revision after prev, written at now: now in microseconds
// since 1970, or prev+1 if that isn't higher (two writes in the same
// microsecond, or the clock went back).
func NextRev(prev int64, now time.Time) int64 {
	return max(now.UnixMicro(), prev+1)
}

// Revision is t's Rev, or for a todo last written before Rev existed, its
// UpdatedAt in microseconds (which NextRev passes on its next write).
func (t Todo) Revision() int64 {
	if t.Rev != 0 || t.UpdatedAt.IsZero() {
		return t.Rev
	}
	return t.UpdatedAt.UnixMicro()
}

// Conflict is what a task's branch would conflict with: another task's
// branch, or the default branch (Base), and in which files.
type Conflict struct {
	// TodoID is the other task (empty for the default branch). On a runner,
	// HubTodoID is the hub's id for it, if it is a hub's task: the hub
	// shows the conflict with its own ids.
	TodoID    string `json:"todo_id,omitempty"`
	HubTodoID string `json:"hub_todo_id,omitempty"`
	Base      bool   `json:"base,omitempty"`
	// Name is the other task's name, or the default branch's.
	Name  string   `json:"name"`
	Files []string `json:"files"`
}

// TodoModels are the model aliases offered for a task; any other Claude
// model id (e.g. "claude-sonnet-5-5") is accepted too.
var TodoModels = []string{"opus", "sonnet", "haiku"}

// CleanModel trims and checks a task's model: empty (the default), an alias
// or a model id, one word of letters, digits and ".-_[]:" starting with a
// letter, so it can never pass as a flag of claude.
func CleanModel(m string) (string, error) {
	m = strings.TrimSpace(m)
	if m == "" {
		return "", nil
	}
	ok := len(m) <= 100 && (m[0] >= 'a' && m[0] <= 'z' || m[0] >= 'A' && m[0] <= 'Z')
	for _, r := range m {
		if !ok {
			break
		}
		ok = r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(".-_[]:", r)
	}
	if !ok {
		return "", fmt.Errorf("invalid model %q: use an alias (%s) or a model id", m, strings.Join(TodoModels, ", "))
	}
	return m, nil
}

// OnRunner reports whether a hub sent the todo to a runner.
func (t Todo) OnRunner() bool { return t.Runner != "" }

// Name is how t is named: its title when it has one, else its prompt's
// first non-empty line without Markdown heading or list marks, on one line
// and at most n characters long.
func (t Todo) Name(n int) string {
	if strings.TrimSpace(t.Title) != "" {
		return t.Title
	}
	return textutil.TitleLine(t.Prompt, n)
}

// WorkFor are the users a run of t is for: its creator, and whoever started
// the run (RunBy) when that is someone else. A task Dash made (CreatedBy 0)
// is for whoever started its run: a person, or the member the hub gave it
// to (store.Store.DashWorkFor). 0 and DeletedUser stand for work that is no
// one's (see dispatch: it goes only to shared runners).
func (t Todo) WorkFor() []int64 {
	creator := t.CreatedBy
	if creator == 0 && t.RunBy > 0 {
		creator = t.RunBy
	}
	out := []int64{creator}
	if t.RunBy != 0 && t.RunBy != creator {
		out = append(out, t.RunBy)
	}
	return out
}

// QueueBefore reports whether a runs before b: prioritised todos first, by
// priority ascending, then oldest first; unprioritised ones after all of
// them, oldest first. Todos created at the same instant (a coarse clock, as
// on Windows) go by id, so the order is the same on every call.
func QueueBefore(a, b Todo) bool {
	switch {
	case a.Priority != nil && b.Priority == nil:
		return true
	case a.Priority == nil && b.Priority != nil:
		return false
	case a.Priority != nil && *a.Priority != *b.Priority:
		return *a.Priority < *b.Priority
	case !a.CreatedAt.Equal(b.CreatedAt):
		return a.CreatedAt.Before(b.CreatedAt)
	}
	return a.ID < b.ID
}

// Finished reports whether a task is done with for good: merged, or failed
// (a task building on it may start then; see BuildsOn).
func (t Todo) Finished() bool { return t.Status == StatusMerged || t.Status == StatusFailed }

// LatestSession is the task's Claude session to build on: its current one,
// else the last it had.
func (t Todo) LatestSession() string {
	if t.SessionID != "" {
		return t.SessionID
	}
	return t.LastSessionID
}

// waitsOn reports whether t has anything to wait for: dependencies, or a
// task it builds on. On a runner, a task from the hub never waits for the
// one it builds on: the hub already did.
func (t Todo) waitsOn() bool {
	return len(t.DependsOn) > 0 || (t.BuildsOn != "" && t.HubTodoID == "")
}

// Blockers returns the todos among all that t waits for: those it depends
// on that aren't merged yet, in t.DependsOn order, then the one it builds
// on while that isn't finished. Ids not in all (deleted) don't block.
func (t Todo) Blockers(all []Todo) []Todo {
	if !t.waitsOn() {
		return nil
	}
	return t.BlockersIn(TodosByID(all))
}

// TodosByID indexes todos by id, for BlockersIn over many todos.
func TodosByID(all []Todo) map[string]Todo {
	byID := make(map[string]Todo, len(all))
	for _, x := range all {
		byID[x.ID] = x
	}
	return byID
}

// BlockersIn is Blockers with the todos already indexed by TodosByID.
func (t Todo) BlockersIn(byID map[string]Todo) []Todo {
	if !t.waitsOn() {
		return nil
	}
	var out []Todo
	for _, id := range t.DependsOn {
		if d, ok := byID[id]; ok && d.Status != StatusMerged {
			out = append(out, d)
		}
	}
	if t.BuildsOn != "" && t.HubTodoID == "" && !slices.Contains(t.DependsOn, t.BuildsOn) {
		if d, ok := byID[t.BuildsOn]; ok && !d.Finished() {
			out = append(out, d)
		}
	}
	return out
}

// GoalNote is a goal coordinator's review note on a task's changes.
type GoalNote struct {
	Goal string    `json:"goal"` // the goal's id
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

// Checks is the outcome of running the project's test command in a worktree.
type Checks struct {
	Command  string `json:"command"`
	Passed   bool   `json:"passed"`
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output"` // tail of combined stdout/stderr
	// "review" (before review) | "merge" (in the merge queue, before
	// landing) | "manual" | "session" (Claude's run_tests, while it works)
	Stage    string    `json:"stage"`
	At       time.Time `json:"at"`
	Duration float64   `json:"duration_s"`
	// Commit is the worktree's commit the checks ran on, when it had no
	// uncommitted changes to tracked files ("" otherwise).
	Commit string `json:"commit,omitempty"`
	// Tree is the git tree of the worktree's files the checks ran on, when
	// they didn't change while the checks ran ("" otherwise): uncommitted
	// changes included, so a run before Dash commits Claude's work counts
	// for the commit. Before review and before landing, Dash runs the checks
	// again unless they passed on that commit or that tree.
	Tree string `json:"tree,omitempty"`
	// Batch, for checks the merge queue ran on several approved tasks at
	// once, are those tasks' ids, in the order they land.
	Batch []string `json:"batch,omitempty"`
	// Short is set when they ran short (Project.MergeTests): a pass then
	// doesn't stand in for the full run before review.
	Short bool `json:"short,omitempty"`
}

// TestsUnavailableExit is the exit status (sysexits' EX_TEMPFAIL) with which
// a test command says the machine can't run the tests just now, rather than
// that they fail: Dash's own scripts/check.sh exits with it while macOS's
// syspolicyd is down and no test binary can start. The merge queue then
// tries the merge again later instead of blaming the tasks, and a task's run
// doesn't send the output to Claude to fix.
const TestsUnavailableExit = 75

// Unavailable reports whether the checks didn't pass because the test
// command couldn't run the tests here just now (TestsUnavailableExit).
func (c Checks) Unavailable() bool {
	return !c.Passed && c.ExitCode == TestsUnavailableExit
}

// Attachment is an uploaded file attached to a todo or a rework note.
type Attachment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
	Size int64  `json:"size"`
	Path string `json:"path"` // absolute path Claude reads it from
}

// ReviewRound is one review of a task that ended with the task going back
// to Claude (a rework, a retry), so the next review can show only what
// changed since (see Todo.Reviews).
type ReviewRound struct {
	// Commit is the head of the task's branch the user reviewed, and Base
	// its merge base with the branch it lands on then (empty: not known,
	// e.g. a hub's copy of a task on a runner, which keeps its own).
	Commit string    `json:"commit,omitempty"`
	Base   string    `json:"base,omitempty"`
	At     time.Time `json:"at"`
	// Comments are the line comments sent with the rework.
	Comments []ReviewComment `json:"comments,omitempty"`
}

// EndReview is the review round a task leaving Review, from before to
// after, ends: the commit reviewed and the comments sent with it (those
// before had and after hasn't). ok is false when it isn't the end of a
// review: the task doesn't go back to Claude.
func EndReview(before, after Todo, now time.Time) (r ReviewRound, ok bool) {
	if before.Status != StatusReview || (after.Status != StatusQueued && after.Status != StatusInProgress) {
		return r, false
	}
	r = ReviewRound{Commit: before.ReviewHead, Base: before.ReviewBase, At: now}
	for _, c := range before.Comments {
		if !slices.ContainsFunc(after.Comments, func(x ReviewComment) bool { return x.ID == c.ID }) {
			r.Comments = append(r.Comments, c)
		}
	}
	return r, true
}

// ReviewComment is a reviewer's comment on a line, or a range of lines, of
// one file in a task's diff.
type ReviewComment struct {
	ID   string `json:"id"`
	File string `json:"file"`
	// Side is "new" when Line and EndLine number the file as it is now,
	// "old" when they number removed lines as the file was before.
	Side    string `json:"side"`
	Line    int    `json:"line"`
	EndLine int    `json:"end_line,omitempty"` // the range's last line; 0: Line alone
	// Code is the lines commented on, as the diff shows them: each starts
	// with "+" (added), "-" (removed) or " " (unchanged).
	Code      string    `json:"code"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
	// Author is the Dash user who wrote it, named on GitHub when it is
	// posted to the task's pull request ("" when Dash can't tell).
	Author string `json:"author,omitempty"`
	// GitHub is the comment's copy on the task's open pull request: nil for a
	// task without one, when it isn't posted.
	GitHub *PostedComment `json:"github,omitempty"`
}

// PostedComment is a Dash comment (ReviewComment) as Dash posted it on a
// task's pull request: a line comment, or, for lines not in the pull
// request's diff, a comment in its conversation (Issue).
type PostedComment struct {
	PR int `json:"pr"` // the pull request's number
	// ID is GitHub's id of the comment, 0 until it is posted (or when
	// posting failed: Error says why).
	ID int64 `json:"id,omitempty"`
	// ReviewID is the review GitHub made to hold a line comment.
	ReviewID int64  `json:"review_id,omitempty"`
	Issue    bool   `json:"issue,omitempty"`
	URL      string `json:"url,omitempty"`
	Error    string `json:"error,omitempty"`
	// Since is when posting started: one never finished (Dash stopped) can
	// be retried after a while.
	Since time.Time `json:"since"`
}

// Posted reports a comment that is on GitHub.
func (p *PostedComment) Posted() bool { return p != nil && p.ID != 0 }

// DiffFile is one file of a task's diff: its path (a rename's old name,
// as the diff's "a/" side names it), the lines it adds and removes, and
// a hash of its part of the diff.
type DiffFile struct {
	Path  string `json:"path"`
	Lines int    `json:"lines"`
	Hash  string `json:"hash"`
}

// ViewedFile is a reviewer's mark on a file of a task's diff: User (0:
// Dash with no accounts) viewed File when its part of the diff hashed Hash.
type ViewedFile struct {
	User int64  `json:"user"`
	File string `json:"file"`
	Hash string `json:"hash"`
}

// MaxViewed bounds a task's viewed marks, across its reviewers.
const MaxViewed = 2000

// MaxReviewFiles bounds a task's ReviewFiles, which go out with the task in
// every list and event. A diff of more files (generated or vendored ones,
// say) keeps none, and its files can't be marked viewed.
const MaxReviewFiles = 500

// ReviewKeyOf is the version of t's diff its ReviewFiles must be read at:
// it changes when a run ends, an edit is saved or the diff's size changes.
func ReviewKeyOf(t Todo) string {
	h := fnv.New64a()
	for _, e := range t.Edits {
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00", e.Path, e.Blob, e.Content)
	}
	return fmt.Sprintf("%d/%x/%d/%d/%d/%s", t.Runs, h.Sum64(), t.DiffFiles, t.DiffAdd, t.DiffDel, t.MergedCommit)
}

// SetReviewFiles records files as t's diff at version key, and drops the
// viewed marks on files that are gone or whose part of the diff changed.
// More than MaxReviewFiles files are kept as none. It reports whether t
// changed.
func (t *Todo) SetReviewFiles(files []DiffFile, key string) bool {
	if len(files) > MaxReviewFiles {
		files = nil
	}
	hash := make(map[string]string, len(files))
	for _, f := range files {
		hash[f.Path] = f.Hash
	}
	kept := slices.DeleteFunc(slices.Clone(t.Viewed), func(v ViewedFile) bool { return hash[v.File] != v.Hash })
	if len(kept) == 0 {
		kept = nil
	}
	if len(files) == 0 {
		files = nil
	}
	changed := t.ReviewKey != key || len(kept) != len(t.Viewed) || !slices.Equal(files, t.ReviewFiles)
	t.ReviewFiles, t.ReviewKey, t.Viewed = files, key, kept
	return changed
}

// SetViewed marks file viewed for user at hash, or clears the mark.
func (t *Todo) SetViewed(user int64, file, hash string, viewed bool) {
	t.Viewed = slices.DeleteFunc(t.Viewed, func(v ViewedFile) bool { return v.User == user && v.File == file })
	if viewed {
		t.Viewed = append(t.Viewed, ViewedFile{User: user, File: file, Hash: hash})
	}
	if len(t.Viewed) == 0 {
		t.Viewed = nil
	}
}

// FileEdit is a file's new content, saved in the web editor. Blob is the git
// object the editor started from, so a file changed since isn't overwritten.
type FileEdit struct {
	Path    string `json:"path"`
	Blob    string `json:"blob"`
	Content string `json:"content"`
}

// PullRequest is the GitHub PR a todo was landed through.
type PullRequest struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	State  string `json:"state"` // OPEN | MERGED | CLOSED
	// HandledSHA is the head commit whose conflicts or failing checks were
	// already sent back to Claude, so the same failure isn't sent twice.
	HandledSHA string `json:"handled_sha,omitempty"`
	// Checks are GitHub's checks on the head, and Status one line on what the
	// merge waits for, both as last seen while Dash followed it.
	Checks []PRCheck `json:"checks,omitempty"`
	Status string    `json:"status,omitempty"`
	// Draft is set while it is a draft: Dash opens a task's pull request as
	// one and marks it ready for review once its checks pass.
	Draft bool `json:"draft,omitempty"`
	// Review is where its review on GitHub stands: PRApproved,
	// PRChangesRequested or PRReviewPending.
	Review string `json:"review,omitempty"`
	// ReviewID is the newest GitHub review whose comments were sent back to
	// Claude, so the same review isn't sent twice.
	ReviewID int64 `json:"review_id,omitempty"`
	// CommentID is the newest comment in its conversation tab that was sent
	// back to Claude, or seen: 1 once followed with none sent yet, 0 for a
	// pull request opened before Dash followed those comments.
	CommentID int64 `json:"comment_id,omitempty"`
	// UpdatedAt is GitHub's updatedAt of the pull request when its reviews
	// and comments were last read whole: until it changes there is nothing
	// new to read.
	UpdatedAt string `json:"updated_at,omitempty"`
	// Waits is what a person has to do on GitHub for it to go on (PRWaitReview,
	// PRWaitMerge, PRWaitBlocked), "" while it waits on Dash, Claude or its
	// checks instead; WaitsSince is when that started. Both as last seen
	// while Dash followed it.
	Waits      string     `json:"waits,omitempty"`
	WaitsSince *time.Time `json:"waits_since,omitempty"`
	// Reply is the answer owed on GitHub to the reviews last sent back to
	// Claude, until it is posted once Claude's fix is pushed (or the fix
	// fails). RepliedID is the newest review answered, so a reply is never
	// posted twice.
	Reply     *PRReply `json:"reply,omitempty"`
	RepliedID int64    `json:"replied_id,omitempty"`
	// Posted are the comments Dash itself posted on it from the line
	// comments in Changes (ReviewComment.GitHub), and the reviews GitHub made
	// to hold them: never sent back to Claude as a reviewer's, even when
	// Dash's gh account also reviews. They stay after the comments are sent.
	Posted []PostedID `json:"posted,omitempty"`
}

// PostedID is one comment Dash posted on a pull request (PullRequest.Posted).
type PostedID struct {
	ID       int64 `json:"id"`
	ReviewID int64 `json:"review_id,omitempty"`
	Issue    bool  `json:"issue,omitempty"`
}

// DashPosted reports whether Dash posted the line comment (issue false) or
// conversation comment (issue true) with GitHub id id.
func (pr *PullRequest) DashPosted(id int64, issue bool) bool {
	return pr != nil && slices.ContainsFunc(pr.Posted, func(p PostedID) bool { return p.ID == id && p.Issue == issue })
}

// DashReview reports whether review id is one GitHub made to hold a line
// comment Dash posted.
func (pr *PullRequest) DashReview(id int64) bool {
	return pr != nil && id != 0 && slices.ContainsFunc(pr.Posted, func(p PostedID) bool { return p.ReviewID == id })
}

// PRReply is what Dash answers on GitHub to reviews sent back to Claude.
type PRReply struct {
	ReviewID int64 `json:"review_id"` // the newest of the reviews sent
	// CommentID is the newest of the conversation comments sent, 0 for none.
	CommentID int64 `json:"comment_id,omitempty"`
	// Reviewers are those who requested changes: asked to review again.
	Reviewers []string `json:"reviewers,omitempty"`
	// Items are what Claude was asked to answer, numbered as in its note.
	Items []PRReplyItem `json:"items,omitempty"`
	// Report is Claude's final message on the fix.
	Report string `json:"report,omitempty"`
	// Dash: Items include line comments from Dash's Changes view that Dash
	// posted on the pull request, sent with a rework.
	Dash bool `json:"dash,omitempty"`
}

// PRReplyItem is one review's text or one line comment, as numbered for
// Claude.
type PRReplyItem struct {
	Ref    int    `json:"ref"`
	Author string `json:"author,omitempty"`
	// Thread is the REST ID of the first comment of a line comment's thread
	// (0 for a review's text): replies go there.
	Thread int64  `json:"thread,omitempty"`
	Where  string `json:"where,omitempty"` // file:line of a line comment
}

// Where a pull request's review on GitHub stands (PullRequest.Review).
const (
	PRApproved         = "approved"
	PRChangesRequested = "changes_requested"
	PRReviewPending    = "pending"
)

// What a person has to do for a pull request to go on (PullRequest.Waits).
const (
	PRWaitReview  = "review"  // ready for review, and nobody has approved it yet
	PRWaitMerge   = "merge"   // approved and green, for a person to merge (on GitHub or from Dash)
	PRWaitBlocked = "blocked" // a failing check no code change fixes (e.g. an unsigned CLA)
)

// WaitsOnGitHub reports a task whose pull request is open on GitHub: it is
// reviewed, and merged or closed, there rather than approved in Dash.
func (t Todo) WaitsOnGitHub() bool { return t.PR != nil && t.PR.State == "OPEN" }

// PRCheck is one GitHub check on a pull request's head.
type PRCheck struct {
	Name  string `json:"name"`
	State string `json:"state"` // pending | passed | failed
	URL   string `json:"url,omitempty"`
}

// Revert records how a merged todo was undone.
type Revert struct {
	Commit string    `json:"commit,omitempty"` // revert commit on the default branch
	PRURL  string    `json:"pr_url,omitempty"` // revert pull request, in "pr" merge mode
	At     time.Time `json:"at"`
}

// MergeJob is a request to land a reviewed Todo's branch on the default branch.
type MergeJob struct {
	TodoID    string
	ProjectID string
	Revert    bool // undo the merged todo instead
}

// ProcessKind distinguishes how a child process is attached.
type ProcessKind string

const (
	ProcWeb  ProcessKind = "web"  // long-running server, piped output, exposes URL
	ProcPTY  ProcessKind = "pty"  // interactive CLI over xterm.js
	ProcTask ProcessKind = "task" // one-shot command (tests, deploy), piped output
)

// Process is a child process started by Dash on behalf of a project.
type Process struct {
	ID        string      `json:"id"`
	ProjectID string      `json:"project_id"`
	Kind      ProcessKind `json:"kind"`
	Command   string      `json:"command"`
	Dir       string      `json:"dir"`
	PID       int         `json:"pid"`
	URL       string      `json:"url,omitempty"`
	Port      int         `json:"port,omitempty"`    // web servers: their $PORT
	TodoID    string      `json:"todo_id,omitempty"` // set for a todo's live preview
	// Preset is the project's command it runs (run | test | deploy), when
	// started from one rather than with a command of its own.
	Preset string `json:"preset,omitempty"`
	// Main says it runs in the project's own checkout, not a task's
	// worktree. With Preset, it is one of the project's quick actions; a
	// running Main terminal is the project's shell. The dashboard goes by
	// these rather than Dir, which on a hub is the runner's clone.
	Main      bool      `json:"main,omitempty"`
	Running   bool      `json:"running"`
	ExitCode  *int      `json:"exit_code,omitempty"`
	StartedAt time.Time `json:"started_at"`
}

// PreviewState is where a todo's live preview is in its life.
type PreviewState string

const (
	PreviewStarting PreviewState = "starting" // server started, its port doesn't answer yet
	PreviewLive     PreviewState = "live"     // the port answers; the proxy serves it
	PreviewCrashed  PreviewState = "crashed"  // the server exited on its own
	PreviewStopped  PreviewState = "stopped"  // stopped (by hand, idle, or the todo left review); only in events
)

// Preview kinds (Project.PreviewKind).
const (
	PreviewWeb      = "web"
	PreviewTerminal = "terminal"
)

// TerminalPreview reports whether p's tasks are previewed in a terminal.
func (p Project) TerminalPreview() bool { return p.PreviewKind == PreviewTerminal }

// Preview is a todo's project run_command running in its worktree, served
// at URL through Dash's reverse proxy (a subdomain per todo); or, for a
// terminal preview (Kind PreviewTerminal), a PTY in the worktree that the UI
// attaches to at /ws/todos/{todo}/preview (no port, no URL).
type Preview struct {
	TodoID    string       `json:"todo_id"`
	ProjectID string       `json:"project_id"`
	ProcessID string       `json:"process_id"`
	Title     string       `json:"title"` // the todo's, for lists of previews
	Kind      string       `json:"kind"`  // PreviewWeb or PreviewTerminal
	Port      int          `json:"port"`
	State     PreviewState `json:"state"`
	// TerminalURL is the WebSocket path (on the Dash serving this preview)
	// that attaches to a terminal preview, as procWS's protocol.
	TerminalURL string `json:"terminal_url,omitempty"`
	// URL is the proxied address, e.g. https://<todo>.preview.example.com/;
	// empty when no preview domain is configured. LocalURL is the server
	// itself, reachable from this computer only. OpenURL is a path on Dash
	// that signs the browser in to the preview and redirects there.
	URL       string    `json:"url,omitempty"`
	LocalURL  string    `json:"local_url,omitempty"`
	OpenURL   string    `json:"open_url,omitempty"`
	ExitCode  *int      `json:"exit_code,omitempty"`
	Reason    string    `json:"reason,omitempty"` // why it stopped (events only)
	StartedAt time.Time `json:"started_at"`
	LastSeen  time.Time `json:"last_seen"` // last proxied request or WebSocket traffic
}

// ChatMessage is one turn of the general chat.
type ChatMessage struct {
	Role    string `json:"role"` // "user" | "assistant"
	Content string `json:"content"`
	// Attachments are files dropped or pasted into a user message.
	Attachments []Attachment `json:"attachments,omitempty"`
	// At is when the message was sent, to place it in a task's timeline.
	At *time.Time `json:"at,omitempty"`
	// CreatedBy is the user who wrote a user message (0 for Claude's
	// answers and messages from before users; DeletedUser once their
	// account is deleted).
	CreatedBy int64 `json:"created_by,omitempty"`
	// Usage is what Claude's answer took (assistant messages only).
	Usage *ChatUsage `json:"usage,omitempty"`
	// Shell is set on a user message that was a shell command the user ran
	// from the chat with a leading "!" (Content is the "!command" as typed):
	// what it printed and how it ended. Claude didn't run it, but sees it on
	// the next turn.
	Shell *ChatShell `json:"shell,omitempty"`
	// Tasks are the tasks Claude's answer made with create_todo, which the
	// chat shows with Queue, Open and Discard buttons (assistant messages
	// only).
	Tasks []ChatTask `json:"tasks,omitempty"`
	// Action is set on a note the user's own action added to the chat (they
	// queued or discarded a task from its card there); Content is the note
	// as the chat shows it. Claude sees it on the next turn.
	Action *ChatAction `json:"action,omitempty"`
	// Tools are the tool calls Claude's answer made, in order (assistant
	// messages only), so the chat shows them where they were when it is
	// loaded again.
	Tools []ChatTool `json:"tools,omitempty"`
	// Wake is set on a user message Dash wrote to a goal's coordinator
	// itself (a wake-up: the goal was made, a task entered review, …):
	// Claude sees it, the goal's chat doesn't show it as the user's. Said is
	// what the user wrote in it, if anything (a message sent with
	// message_goal), which the chat shows as theirs.
	Wake bool   `json:"wake,omitempty"`
	Said string `json:"said,omitempty"`
}

// ChatTool is a tool call a chat answer made, as the chat shows it. Its
// input and output are capped (see the api package's chatTool).
type ChatTool struct {
	ID    string          `json:"id,omitempty"`
	Tool  string          `json:"tool"`
	Input json.RawMessage `json:"input,omitempty"`
	// Pos is how many bytes of the answer's Content came before the call.
	Pos    int    `json:"pos"`
	Output string `json:"output,omitempty"`
	// IsError: the call failed. Cut: it had no result (the turn stopped
	// while it ran).
	IsError    bool  `json:"is_error,omitempty"`
	Cut        bool  `json:"cut,omitempty"`
	DurationMS int64 `json:"duration_ms,omitempty"`
}

// PastChat is a conversation put aside with New chat, which can be opened
// again. Lists of them leave Messages out.
type PastChat struct {
	ID    string    `json:"id"`
	Title string    `json:"title"`
	At    time.Time `json:"at"` // when it was put aside
	Count int       `json:"count"`
	// Messages is the conversation, when it is opened.
	Messages []ChatMessage `json:"messages,omitempty"`
}

// ChatTask is a task a chat answer made.
type ChatTask struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
}

// ChatAction is what the user did to a task from its card in a chat.
type ChatAction struct {
	Kind  string `json:"kind"` // ChatQueued or ChatDiscarded
	Todo  string `json:"todo"`
	Title string `json:"title,omitempty"`
}

// The kinds of ChatAction.
const (
	ChatQueued    = "queued"
	ChatDiscarded = "discarded"
)

// ChatShell is a "!" command run from a chat, and its result.
type ChatShell struct {
	Command string `json:"command"`
	// Dir is where it ran (on Runner, when that's not this Dash).
	Dir    string `json:"dir,omitempty"`
	Runner string `json:"runner,omitempty"`
	// Output is its stdout and stderr together, capped: a long one keeps its
	// start and end (Truncated says so, and the output marks the cut).
	Output    string `json:"output"`
	Truncated bool   `json:"truncated,omitempty"`
	// ExitCode is its exit status; -1 when it didn't exit on its own (Error
	// says why: timed out, stopped, couldn't start).
	ExitCode   int    `json:"exit_code"`
	Error      string `json:"error,omitempty"`
	DurationMS int64  `json:"duration_ms,omitempty"`
}

// ChatUsage is the tokens and time one chat answer took.
type ChatUsage struct {
	InputTokens         int64 `json:"input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	CacheReadTokens     int64 `json:"cache_read_tokens,omitempty"`
	CacheCreationTokens int64 `json:"cache_creation_tokens,omitempty"`
	// ThinkingMS is the time spent in thinking blocks; DurationMS the whole answer.
	ThinkingMS int64 `json:"thinking_ms,omitempty"`
	DurationMS int64 `json:"duration_ms,omitempty"`
}

// Kinds of a task's Claude run (TodoRun.Kind).
const (
	RunFirst       = "first"       // the task's first run, with the full prompt
	RunNotes       = "notes"       // its session resumed with new notes (rework, failing tests)
	RunInterrupted = "interrupted" // its session resumed after an interruption
	RunRetry       = "retry"       // a fresh session with the full prompt on a task that ran before: its session was lost
)

// TodoRun is one Claude run on a task: when it started, what kind of run it
// was, the model, and the tokens (ChatUsage, flattened), turns, cost and
// time it took.
type TodoRun struct {
	At    time.Time `json:"at"`
	Kind  string    `json:"kind"`
	Model string    `json:"model,omitempty"`
	ChatUsage
	Turns   int     `json:"turns,omitempty"`
	CostUSD float64 `json:"cost_usd,omitempty"`
	// Estimated: CostUSD is Dash's estimate from the run's tokens (see
	// internal/spend), not a cost the agent reported: a Codex run, or a
	// run stopped before Claude Code reported its cost.
	Estimated bool `json:"cost_estimated,omitempty"`
	// Seconds is how long the run took (0: not recorded, a run from before
	// Dash kept it).
	Seconds int `json:"seconds,omitempty"`
}

// RunEvent is one step of a todo's worker: a Claude run's text, tool calls
// and results, its boundaries, and Dash's own progress notes.
type RunEvent struct {
	// "run_start" | "run_end" | "prompt" (notes sent to Claude) | "text" |
	// "tool_use" | "tool_result" | "result" | "status" (a Dash note)
	Kind    string          `json:"kind"`
	Text    string          `json:"text,omitempty"`
	ID      string          `json:"id,omitempty"` // tool_use id (tool_use, tool_result)
	Tool    string          `json:"tool,omitempty"`
	Input   json.RawMessage `json:"input,omitempty"`
	IsError bool            `json:"is_error,omitempty"`
	Turns   int             `json:"turns,omitempty"`    // result
	CostUSD float64         `json:"cost_usd,omitempty"` // result
	// Tasks are the other tasks a "status" note is about (a conflict note
	// from one, an active_work call's answer): the run log links them.
	Tasks []TaskRef `json:"tasks,omitempty"`
	At    time.Time `json:"at"`
}

// EventType names a WebSocket event broadcast to dashboards.
type EventType string

const (
	EvProjectUpdated EventType = "project.updated"
	EvProjectDeleted EventType = "project.deleted"
	EvTodoUpdated    EventType = "todo.updated"
	EvTodoDeleted    EventType = "todo.deleted"
	EvTodoOutput     EventType = "todo.output" // agent progress line
	EvTodoEvent      EventType = "todo.event"  // a structured RunEvent of the worker
	EvGitOp          EventType = "git.op"      // a git/gh command ran
	EvMergeQueue     EventType = "merge.queue" // merge queue depth / current job
	EvProcUpdated    EventType = "process.updated"
	EvPermission     EventType = "permission.updated" // Claude asked to use a tool, or a request was answered
	EvUsage          EventType = "usage.updated"      // subscription rate-limit usage / queue pause state
	EvCI             EventType = "ci.updated"         // GitHub Actions status of a project's default branch
	EvRemote         EventType = "remote.updated"     // how the default branch compares with origin's, after a fetch
	EvCheckouts      EventType = "checkouts.updated"  // a hub's project: the runners whose checkout is behind origin; Data is []Checkout
	EvRunnerDisk     EventType = "runner.disk"        // a hub's runner's free disk space fell below its threshold, or is back above it; Data is RunnerDisk
	EvPreview        EventType = "preview.updated"    // a todo's live preview started, came up, crashed or stopped
	EvScanRun        EventType = "scan.run"           // a scan started, progressed or finished; Data is the ScanRun
	EvScanSettings   EventType = "scan.settings"      // a scan's schedule was turned on/off or edited; Data is the ScanSetting
	EvClaudeStatus   EventType = "claude.status"      // Claude's status page changed (internal/claudestatus); Data is its Status
	EvScanTemplate   EventType = "scan.template"      // a Dash scan template was created, edited or deleted; Data is {"name": …, "deleted": bool}
	EvGoalUpdated    EventType = "goal.updated"       // a goal was created or changed; Data is the Goal (without its log)
	EvGoalDeleted    EventType = "goal.deleted"       // a goal was deleted (its tasks stay, without it); Data is the Goal as it was (without its log)
	EvDeployUpdated  EventType = "deploy.updated"     // a deploy was queued, moved on or finished; Data is the Deploy (without its log)
	EvReleases       EventType = "releases.updated"   // a project's unreleased commits or how far its environments are behind were counted again (GET /api/releases); no Data
	EvProjectChat    EventType = "project.chat"       // a user's own chat about a project was saved or cleared, or a turn of it began or ended; Data is {"busy": bool} from a turn, nil from a save. Sent to that user only
	EvPlanningCard   EventType = "planning.card"      // a planning card was created, changed, moved, commented, linked or deleted; Data is {"card": id, "deleted": bool}
	EvPlanningWork   EventType = "planning.work"      // a task or goal linked to planning cards changed; Data is {"cards": [ids]}
	EvPlanningBoards EventType = "planning.boards"    // the org's planning boards were added, renamed, reordered or deleted (a deleted one's cards moved)
	EvSpendWarning   EventType = "spend.warning"      // a task or project reached 80% of a spending cap; Data is SpendWarning
)

// PlanningEvent reports whether t is a Planning event: all a planner's
// dashboard receives.
func PlanningEvent(t EventType) bool { return strings.HasPrefix(string(t), "planning.") }

// RunnerDisk is a runner's disk space crossing its low-space threshold.
type RunnerDisk struct {
	RunnerID   string `json:"runner_id"`
	RunnerName string `json:"runner_name"`
	OrgID      int64  `json:"-"`
	// Low: it fell below the threshold (false: it is back above it).
	Low bool `json:"low"`
	// Message says how much is left and what takes the most space.
	Message string `json:"message,omitempty"`
	// Projects are the hub's projects linked to the runner: their webhooks
	// are told.
	Projects []string `json:"projects,omitempty"`
}

// Checkout is a runner's main checkout of a hub's project that is behind
// origin: another runner (or anyone) pushed, and the runner couldn't, or
// hasn't yet, fast-forwarded it. A hub keeps the latest of these its runners
// reported; a Dash without runners has at most one per project, its own.
type Checkout struct {
	Runner     string    `json:"runner,omitempty"` // the runner's id ("" = this Dash's own checkout)
	RunnerName string    `json:"runner_name,omitempty"`
	Branch     string    `json:"branch"`
	Behind     int       `json:"behind"` // origin's commits the checkout's branch doesn't have
	Ahead      int       `json:"ahead,omitempty"`
	Stuck      string    `json:"stuck,omitempty"` // why it was left behind ("" = it may still fast-forward)
	Since      time.Time `json:"since,omitzero"`  // when it was first reported behind
	// DashOwned: the runner cloned it and keeps it in sync on its own
	// (Project.DashOwnsCheckout), so there is nothing to pull by hand; Stuck
	// is then a failure (no network, permissions).
	DashOwned bool `json:"dash_owned,omitempty"`
}

// Event is the envelope for everything pushed over /ws/events.
type Event struct {
	Type      EventType `json:"type"`
	ProjectID string    `json:"project_id,omitempty"`
	TodoID    string    `json:"todo_id,omitempty"`
	Data      any       `json:"data,omitempty"`
	Time      time.Time `json:"time"`
	// OrgID is the organization the event belongs to, when the publisher
	// knows it; otherwise the event hub finds it from ProjectID. Events with
	// neither are about Dash as a whole (usage, the merge queue's depth,
	// runners). Never sent to clients.
	OrgID int64 `json:"-"`
	// UserID, if set, is the only user the event is for (their own
	// project chat, say): the hub sends it to their dashboards and to
	// nobody else, not even another Dash. Never sent to clients.
	UserID int64 `json:"-"`
}

// ErrInvalidTransition is returned when a status change is not allowed.
type ErrInvalidTransition struct{ From, To TodoStatus }

func (e ErrInvalidTransition) Error() string {
	return fmt.Sprintf("invalid status transition %s → %s", e.From, e.To)
}

// Owner is who a credential acts as: a user, in one org. Both are required.
type Owner struct {
	User int64 `json:"user_id"`
	Org  int64 `json:"org_id"`
}

// Valid reports whether o names both a user and an org.
func (o Owner) Valid() bool { return o.User > 0 && o.Org > 0 }
