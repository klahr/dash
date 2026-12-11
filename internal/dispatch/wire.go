// Package dispatch sends a hub's tasks to the runners (`dash runner`) their
// projects are linked to, and keeps the hub's copy of each task in step with
// what its runner reports.
//
// The hub coordinates: it stores the projects and their tasks, picks a
// runner for each queued task (one with the labels its project runs on, in the
// project's org, online, not paused, not at its usage limit and below its
// parallel limit) and sends it there over the runner's tunnel. The runner
// runs the task in its own clone of the project's git remote, with its
// owner's Claude login, and reports back on POST /runner/report. Approved
// work lands through the remote: in "pr" mode (the default on GitHub) the
// runner pushes the task's branch and opens a pull request, which it merges
// once its checks pass (unless the project turned that off); in "local"
// mode it squashes the task onto the default branch in its clone, runs the
// checks and pushes it to origin, merging again on top of origin when
// another runner (or anyone) pushed first. The hub marks the task merged
// once the runner reports it. Nothing merges on the hub.
//
// The runner checks every task against the projects linked to it (see the
// api package's hub task routes): it takes work only for a project the hub
// linked to it (by the hub's project id, which it keeps with its checkout),
// in the org it was registered for, cloned or adopted inside its own
// projects root, and ignores anything else.
package dispatch

import (
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/klahr/dash/internal/claudecli"
	"github.com/klahr/dash/internal/disk"
	"github.com/klahr/dash/internal/doctor"
	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/usage"
)

// Link is PUT /api/hub/projects/{hub project id} on a runner: the hub
// links one of its projects to the runner, which clones RemoteURL into
// <its projects root>/<org folder>/<owner>/<repo>, adopts a clone of RemoteURL
// already in that folder, or finds its checkout from an earlier link by
// the hub's project id.
type Link struct {
	Name      string `json:"name"`
	RemoteURL string `json:"remote_url"`
	// CloneURL is the hub project's model.Project.CloneURL: when set the
	// runner clones it as it is, else RemoteURL over its -github-protocol (auto: SSH, else HTTPS with gh).
	CloneURL      string `json:"clone_url,omitempty"`
	DefaultBranch string `json:"default_branch"`
	// WorkBranch is the branch the hub's tasks start from and land on when
	// it isn't DefaultBranch (the hub's branch switcher); "" means DefaultBranch.
	WorkBranch string `json:"work_branch,omitempty"`
	OrgID      int64  `json:"org_id"`
	// OrgFolder is the org's folder name (store.Org.ProjectFolder), the
	// same one the hub's own projects of the org go in: the runner keeps
	// its clones of the org's projects in <projects root>/<OrgFolder>/.
	// Older hubs don't send it; the runner then uses org-<OrgID>.
	OrgFolder string `json:"org_folder,omitempty"`
	// MergeMode is the hub project's model.Project.MergeMode: "" or "local"
	// lands approved work by pushing it to the default branch, "pr" through
	// a pull request.
	MergeMode string `json:"merge_mode,omitempty"`
	// MergeModeSet is whether the hub's user chose MergeMode. A default
	// "pr" falls back to "local" on a runner without gh, so runners don't
	// need gh unless someone asked for pull requests.
	MergeModeSet bool `json:"merge_mode_set,omitempty"`
	// TaskInstructions are the hub project's extra instructions for Claude
	// (model.Project.TaskInstructions). The link is sent again whenever it changes,
	// so the runner's copy follows the hub's.
	TaskInstructions string `json:"task_instructions,omitempty"`
	// Agent is the hub project's model.Project.Agent: the agent provider
	// its tasks run on ("": Claude Code, as from older hubs).
	Agent string `json:"agent,omitempty"`
	// AutoApprove is the hub project's model.Project.AutoApprove: finished
	// tasks whose tests pass skip review and go straight to merging. It is
	// nil from hubs that predate it; the runner then keeps its own setting.
	AutoApprove *bool `json:"auto_approve,omitempty"`
	// AutoApproveRules are the hub project's model.Project.AutoApproveRules:
	// the conditions AutoApprove checks on the runner. Nil from older hubs
	// (the runner keeps its own) or for the defaults.
	AutoApproveRules *model.AutoApproveRules `json:"auto_approve_rules,omitempty"`
	// CloseNoChanges is the hub project's model.Project.CloseNoChanges:
	// finished tasks that change no files are closed without review. Nil
	// from hubs that predate it; the runner then keeps its own setting.
	CloseNoChanges *bool `json:"close_no_changes,omitempty"`
	// MaxAutoFixes is the hub project's model.Project.MaxAutoFixes: how many
	// times failing tests or merge conflicts go back to Claude on their own.
	// Nil (older hubs) keeps the runner's setting.
	MaxAutoFixes *int `json:"max_auto_fixes,omitempty"`
	// TestTimeoutMinutes is the hub project's model.Project.TestTimeoutMinutes:
	// how long a run of TestCommand may take (0: the default). Nil (older
	// hubs) keeps the runner's setting.
	TestTimeoutMinutes *int `json:"test_timeout_minutes,omitempty"`
	// MergeBatch is the hub project's model.Project.MergeBatch: how many
	// approved tasks the runner's merge queue may test together. Nil (older
	// hubs) keeps the runner's setting.
	MergeBatch *int `json:"merge_batch,omitempty"`
	// MergeTests is the hub project's model.Project.MergeTests: whether the
	// merge queue runs the test command short. Nil (older hubs) keeps the
	// runner's setting.
	MergeTests *string `json:"merge_tests,omitempty"`
	// The hub project's shell commands (setup, test, run, deploy), which
	// the runner's clone takes.
	SetupCommand string `json:"setup_command,omitempty"`
	TestCommand  string `json:"test_command,omitempty"`
	RunCommand   string `json:"run_command,omitempty"`
	// Environments are the hub project's model.Project.Environments: where
	// it deploys and how. The commands of those the runner must not run
	// are sent empty (Held: model.CmdDeploy for all of them, or
	// model.HeldEnvKind for one whose runner labels it lacks), so it
	// refuses to deploy there even if asked.
	Environments []model.Environment `json:"environments,omitempty"`
	// DeployCommand and DeployRunsOn are from hubs older than
	// environments: the runner makes them its environment "production"
	// (model.Project.MigrateDeploy).
	DeployCommand string   `json:"deploy_command,omitempty"`
	DeployRunsOn  []string `json:"deploy_runs_on,omitempty"`
	// The hub project's preview settings (model.Project.PreviewKind and
	// PreviewCommand), taken like its commands: a terminal preview is a shell.
	PreviewKind    string `json:"preview_kind,omitempty"`
	PreviewCommand string `json:"preview_command,omitempty"`
	// Screenshots are the hub project's model.Project.Screenshots: the
	// runner takes them when it finishes a task. Their setup command is
	// held like the other commands (model.CmdScreenshot).
	Screenshots *model.ScreenshotSettings `json:"screenshots,omitempty"`
	// Held are the commands the runner must not run, by kind
	// (model.CommandKinds), each with why; they are sent empty. See
	// model.Project.CommandApproved.
	Held map[string]string `json:"held,omitempty"`
}

// Linked is the runner's answer to Link: its project for the hub's.
type Linked struct {
	ProjectID string `json:"project_id"`
	// DefaultBranch is the clone's default branch: origin's, which may
	// differ from the one the hub guessed when the project was made.
	DefaultBranch string `json:"default_branch,omitempty"`
	// Path is where the runner keeps its checkout: <its projects
	// folder>/<org folder>/<owner>/<repo> (or <repo>-2, … when that folder holds
	// something else). It is sent with every link, so it follows the
	// runner's clone when the runner moves it (see api.MoveHubClones).
	Path string `json:"path,omitempty"`
	// Adopted is whether a clone of the remote was already there and the
	// runner took it over instead of cloning.
	Adopted bool `json:"adopted,omitempty"`
}

// Task is POST /api/hub/tasks on a runner: run the hub's task.
type Task struct {
	HubTodoID    string `json:"hub_todo_id"`
	HubProjectID string `json:"hub_project_id"`
	Title        string `json:"title"`
	Prompt       string `json:"prompt"`
	// Model is the task's claude --model (empty: the runner's default).
	Model string `json:"model,omitempty"`
	// BuildsOn is the hub's id of the task this one builds on: the runner
	// continues that task's Claude session if it ran there (otherwise the
	// task starts fresh).
	BuildsOn string `json:"builds_on,omitempty"`
	// Feedback is all of the hub's notes for Claude (rework requests); the
	// runner adds those it doesn't have yet.
	Feedback []string `json:"feedback,omitempty"`
	// Attachments are the task's files (its own and its rework notes', such
	// as a Draw picture), each sent first to UploadPath under the same id.
	// Path is where the hub keeps it, as the prompt and notes name it: the
	// runner names its own copy there instead.
	Attachments []model.Attachment `json:"attachments,omitempty"`
	// Fresh starts the task over; otherwise a task the runner already has
	// (sent back for rework, or interrupted) continues in its worktree and
	// Claude session.
	Fresh bool `json:"fresh,omitempty"`
	// Disk are the runner's disk thresholds as the hub has them now: the
	// runner doesn't start the task with less free than they allow.
	Disk *disk.Settings `json:"disk,omitempty"`
	// StartNow: the user asked to start the task now, despite the weekly
	// pace, and the hub may have picked this runner although its queue
	// waits for the pace. The runner's queue lets it start then too (an
	// older runner keeps it queued until the pace allows).
	StartNow bool `json:"start_now,omitempty"`
	// Rejoin: the hub sends the task back because the runner said it was
	// still running it (see model.Todo.Rejoin). If the runner finished it
	// meanwhile (review, merging, merged, failed or canceled), it doesn't
	// start it again but answers with Accepted.Done.
	Rejoin bool `json:"rejoin,omitempty"`
	// TakesDone: the hub understands Accepted.Done. An older hub, which
	// would take that answer for "started", gets the error instead.
	TakesDone bool `json:"takes_done,omitempty"`
	// Retries: the hub queues the task again when the runner reports it
	// waiting for a retry (TaskState.Retry), and sends it back once its
	// project has a place. An older hub doesn't, so the runner then sends
	// failed checks back to Claude at once (model.Todo.HubRetries).
	Retries bool `json:"retries,omitempty"`
	// For are the hub's users this run of the task is for
	// (model.Todo.WorkFor; 0: Dash's own work). The runner takes work for
	// anyone but its owner only as a shared runner, with its API key alone
	// (model.Todo.SharedWork); an older hub, which doesn't say, counts as
	// someone else.
	For []int64 `json:"for,omitempty"`
	// CapUSD is the task's spending cap on the hub (model.TaskCap; 0:
	// none), and SpentUSD what the hub counts it cost so far: the runner
	// stops its run once it has cost CapUSD-SpentUSD more (an older runner
	// doesn't, and the hub's day and month caps still hold).
	CapUSD   float64 `json:"cap_usd,omitempty"`
	SpentUSD float64 `json:"spent_usd,omitempty"`
	// Agent is the agent provider the task runs with, sent when its project
	// falls back to other agents (model.Project.AgentFallback): its own
	// (Link.Agent) or the one the hub fell back to. "": the project's.
	Agent string `json:"agent,omitempty"`
	// LiveCommit and LiveConflicts are model.Todo's: the commit, made from
	// live edits on this runner, the task's branch starts at.
	LiveCommit    string   `json:"live_commit,omitempty"`
	LiveConflicts []string `json:"live_conflicts,omitempty"`
}

// UploadPath is PUT on a runner: the hub sends one of a task's attachments
// (Task.Attachments), its bytes as the body and its name in ?name=, before
// the task. The runner keeps it under the hub's id {id}; sending it again
// changes nothing.
const UploadPath = "/api/hub/uploads/{id}"

// UploadPathFor is UploadPath for the attachment id named name.
func UploadPathFor(id, name string) string {
	return strings.Replace(UploadPath, "{id}", url.PathEscape(id), 1) + "?name=" + url.QueryEscape(name)
}

// ChatFilesPath is POST on a runner: before a chat turn that runs there
// with attached files, the hub names them (ChatFiles) and the runner
// answers which it hasn't got yet (ChatFilesMissing), which the hub then
// sends to UploadPath. The chat's messages name the files by the hub's ids
// and paths; the runner reads its own copies. A runner too old for this
// answers 403 ("doesn't offer this"): it can't take files for its chat.
const ChatFilesPath = "/api/hub/chat-files"

// ChatFile is one file attached to a chat turn, by the hub's id.
type ChatFile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// ChatFiles is the body of ChatFilesPath.
type ChatFiles struct {
	Files []ChatFile `json:"files"`
}

// ChatFilesMissing is the runner's answer to ChatFiles: the ids of the
// files it wants sent.
type ChatFilesMissing struct {
	Missing []string `json:"missing"`
}

// Accepted is the runner's answer to Task.
type Accepted struct {
	ID      string `json:"id"`      // the runner's todo id
	Resumed bool   `json:"resumed"` // it continues the runner's earlier run
	// Done: the runner didn't start the task, as it has merged it already
	// (or is merging it, or, for a Task.Rejoin, finished it otherwise);
	// this is where the task stands there. Older runners (and any runner,
	// to a hub without Task.TakesDone) answer a merged task with a 400
	// error ending in AlreadyMerged instead.
	Done *TaskState `json:"done,omitempty"`
	// Rev is the runner's copy's model.Todo.Rev once it took the task: the
	// hub ignores reports of it with a lower Rev (TaskState.Rev). 0 from an
	// older runner.
	Rev int64 `json:"rev,omitempty"`
}

// Ack is a runner's answer to a change the hub asks of one of its tasks
// (approve, cancel): its copy's model.Todo.Rev once it made the change, so
// the hub ignores reports built before (TaskState.Rev). An older runner
// answers without it (or with no body), which leaves Rev 0.
type Ack struct {
	Rev int64 `json:"rev,omitempty"`
}

// AlreadyMerged ends an older runner's error (400 Bad Request) for a task
// the hub sent again after the runner merged it.
const AlreadyMerged = "this task was already merged"

// Report is POST /runner/report: a runner's news for its hub.
type Report struct {
	Parallel int `json:"parallel"` // the runner's own -parallel
	// Terminals: the runner opens terminals for its owner from the hub
	// (always, now; older runners only with -hub-commands).
	Terminals bool `json:"terminals,omitempty"`
	// ChatCommands: its chats run "!" commands for its owner (its chat
	// isn't read-only).
	ChatCommands bool            `json:"chat_commands,omitempty"`
	Usage        *usage.Snapshot `json:"usage,omitempty"`
	// Claude is the runner's Claude Code CLI: its version and what looks
	// changed about it (nil from a runner older than this field).
	Claude *claudecli.Status `json:"claude,omitempty"`
	// Agents are the agent CLIs the runner can run: each one's version,
	// whether it is installed and logged in, its warnings and features
	// (nil from a runner older than this field: the hub goes by Claude).
	Agents []model.AgentStatus `json:"agents,omitempty"`
	// Disk is the free space where the runner keeps its projects (and its
	// cache folder, when that is on another disk), the largest folders in
	// that cache folder when space is low, and its Go build cache (nil
	// from a runner older than this field).
	Disk *disk.Status `json:"disk,omitempty"`
	// EnvFiles are the environments the runner has a secrets file for
	// (~/.dash/env/<name>.env): their names, never what is in them.
	EnvFiles []string `json:"env_files,omitempty"`
	// Doctor is the runner's latest setup checks (nil from a runner older
	// than this field, or before its first run ends).
	Doctor *doctor.Report `json:"doctor,omitempty"`
	Tasks  []TaskState    `json:"tasks,omitempty"`
	// Complete: Tasks lists every hub task the runner has that isn't
	// finished (queued, in progress or merging), so a task the hub has
	// running or merging there that isn't listed is gone from the runner
	// (see Dispatcher.reconcile). False from a runner older than this
	// field, whose reports the hub doesn't take for complete.
	Complete bool `json:"complete,omitempty"`
	// Procs are the hub's projects whose processes (run/test/deploy
	// commands, terminals) on the runner changed since the last report: the
	// hub tells their dashboards to list them again.
	Procs []string `json:"procs,omitempty"`
	// Pushes are the runner's pushes to origin since its last report: the
	// hub tells the project's other runners (OriginMoved).
	Pushes []Push `json:"pushes,omitempty"`
	// Checkouts are the runner's clones of the hub's projects whose
	// checkout is behind origin, all of them every time (none: none is).
	// Nil from a runner older than this field: the hub keeps what it had.
	Checkouts *[]CheckoutState `json:"checkouts,omitempty"`
	// Permissions are the tool calls Claude asks to make in the hub's tasks
	// that wait for a human's answer on the runner, all of them every time
	// (none: none waits). The hub shows them on its board and answers them
	// with PermissionPath.
	Permissions []Permission `json:"permissions,omitempty"`
	// Previews are the runner's live previews of the hub's tasks, all of
	// them every time (none: none runs). Nil from a runner older than this
	// field: the hub keeps what it had.
	Previews *[]PreviewState `json:"previews,omitempty"`
}

// PreviewState is a runner's live preview of one of the hub's tasks: the
// runner's model.Preview, with its own ids, and the hub's id of the task.
type PreviewState struct {
	HubTodoID string        `json:"hub_todo_id"`
	Preview   model.Preview `json:"preview"`
}

// Permission is a permission request of one of the hub's tasks, pending on
// the runner (perm.Request, with the hub's task id).
type Permission struct {
	ID        string          `json:"id"` // the runner's request id
	HubTodoID string          `json:"hub_todo_id"`
	Tool      string          `json:"tool"`
	Input     json.RawMessage `json:"input,omitempty"`
	Created   time.Time       `json:"created"`
}

// PermissionPath is POST on a runner: the hub answers the permission
// request {id} of its task {htid}; the body is a PermissionAnswer.
const PermissionPath = "/api/hub/tasks/{htid}/permissions/{id}"

// PermissionAnswer is how a permission request was answered: allow,
// always or deny, with the user's answers to a question (perm.AskTool).
type PermissionAnswer struct {
	Decision string            `json:"decision"`
	Message  string            `json:"message,omitempty"`
	Answers  map[string]string `json:"answers,omitempty"`
}

// Push is a runner's push of a hub's project's branch to origin.
type Push struct {
	HubProjectID string `json:"hub_project_id"`
	Branch       string `json:"branch"`
	SHA          string `json:"sha"`
}

// CheckoutState is a runner's checkout of a hub's project that is behind
// origin (queue.RemoteStatus).
type CheckoutState struct {
	HubProjectID string `json:"hub_project_id"`
	Branch       string `json:"branch"`
	Behind       int    `json:"behind"`
	Ahead        int    `json:"ahead,omitempty"`
	Stuck        string `json:"stuck,omitempty"`
	DashOwned    bool   `json:"dash_owned,omitempty"` // model.Checkout.DashOwned
}

// OriginMovedPath is POST on a runner: the hub tells it that another
// runner pushed a branch of the hub's project {hpid}; the body is an
// OriginMoved. The runner fetches and brings its checkout up to date.
const OriginMovedPath = "/api/hub/projects/{hpid}/origin"

// OriginMoved is "origin's Branch now points at SHA".
type OriginMoved struct {
	Branch string `json:"branch"`
	SHA    string `json:"sha"`
}

// TaskState is where one of the hub's tasks is on the runner.
type TaskState struct {
	HubTodoID string           `json:"hub_todo_id"`
	ID        string           `json:"id"`
	Status    model.TodoStatus `json:"status"`
	Paused    bool             `json:"paused,omitempty"`
	Error     string           `json:"error,omitempty"`
	Summary   string           `json:"summary,omitempty"`
	Branch    string           `json:"branch,omitempty"`
	DiffFiles int              `json:"diff_files,omitempty"`
	DiffAdd   int              `json:"diff_add,omitempty"`
	DiffDel   int              `json:"diff_del,omitempty"`
	// NoChanges is model.Todo.NoChanges: the task changed no files.
	NoChanges bool    `json:"no_changes,omitempty"`
	CostUSD   float64 `json:"cost_usd,omitempty"`
	// CapHit is model.Todo.CapHit: the spending cap its run stopped at.
	CapHit   float64            `json:"cap_hit,omitempty"`
	Runs     int                `json:"runs,omitempty"`
	RunStats []model.TodoRun    `json:"run_stats,omitempty"`
	Checks   *model.Checks      `json:"checks,omitempty"`
	PR       *model.PullRequest `json:"pr,omitempty"`
	// AutoApproval is model.Todo.AutoApproval: what the auto-approve rules
	// made of the task on the runner.
	AutoApproval *model.AutoApproval `json:"auto_approval,omitempty"`
	// Screenshots are the task's before/after screenshots on the runner;
	// the hub gets their pictures from it (GET /api/hub/tasks/{id}/screenshots/{name}).
	Screenshots *model.ScreenshotSet `json:"screenshots,omitempty"`
	// MergedCommit is the commit that landed the task on origin's default
	// branch, Revert how it was undone since, and RevertConflict the files
	// a revert conflicted in (the hub then queues a task to undo it by hand).
	MergedCommit   string        `json:"merged_commit,omitempty"`
	Revert         *model.Revert `json:"revert,omitempty"`
	RevertConflict []string      `json:"revert_conflict,omitempty"`
	// MergeStep is model.Todo.MergeStep: where the task is in the runner's
	// merge queue (the task ahead by its hub id).
	MergeStep *model.MergeStep `json:"merge_step,omitempty"`
	// Conflicts are what the task's branch conflicts with on the runner
	// (other tasks there, by their hub ids, and the default branch).
	Conflicts []model.Conflict `json:"conflicts,omitempty"`
	// Links are the times the task met other tasks on the runner (conflicts
	// found, conflict notes), the other tasks by their hub ids too.
	Links []model.Link `json:"links,omitempty"`
	// Session: the runner still has the task's worktree and Claude
	// session, so it can continue the task.
	Session bool `json:"session,omitempty"`
	// Checking is model.Todo.Checking: the task's Claude session is over
	// and the runner runs its checks, so it doesn't hold a place in its
	// project's limit (model.Project.MaxParallel) on the hub.
	Checking bool `json:"checking,omitempty"`
	// Retry, with Status queued, is model.Todo.Retry: the task's checks
	// failed, and it waits on the runner for the hub to send it again when
	// its project has a place (only for a hub that sent Task.Retries).
	Retry     bool      `json:"retry,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
	// Rev is the runner's model.Todo.Rev of its copy: it rises with every
	// change there. The hub ignores a report of the task with a lower Rev
	// than it applied or than the runner answered a change of the hub's with
	// (model.Todo.RunnerRev): that report was built before. 0 from a runner
	// older than this field: the hub applies its reports as they come.
	Rev int64 `json:"rev,omitempty"`
	// Output is the task's latest progress line and Events its worker's
	// events since the runner's last report, for the hub's dashboards.
	Output string           `json:"output,omitempty"`
	Events []model.RunEvent `json:"events,omitempty"`
}

// StateOf is what a runner reports about its copy t of a hub's task.
func StateOf(t model.Todo) TaskState {
	s := TaskState{
		HubTodoID: t.HubTodoID, ID: t.ID, Status: t.Status, Paused: t.Paused, Error: t.Error, Summary: t.Summary,
		DiffFiles: t.DiffFiles, DiffAdd: t.DiffAdd, DiffDel: t.DiffDel, NoChanges: t.NoChanges, CostUSD: t.CostUSD, CapHit: t.CapHit, Runs: t.Runs, RunStats: t.RunStats,
		Checks: t.Checks, PR: t.PR, MergeStep: t.MergeStep, AutoApproval: t.AutoApproval, Screenshots: t.Screenshots.Clone(), MergedCommit: t.MergedCommit, Revert: t.Revert, RevertConflict: t.RevertConflict,
		Conflicts: t.Conflicts, Links: t.Links, Session: t.Worktree != nil && t.SessionID != "", UpdatedAt: t.UpdatedAt,
		Checking: t.Checking, Retry: t.Retry, Rev: t.Revision(),
	}
	if t.Worktree != nil {
		s.Branch = t.Worktree.Branch
	}
	return s
}

// MergePR is POST /api/hub/tasks/{id}/merge-pr on a runner: merge the
// task's pull request on GitHub with Method (the hub project's
// model.Project.MergeMethod; "" for the repository's default).
type MergePR struct {
	Method string `json:"method,omitempty"`
}

// GitHubCall is POST /api/hub/github/{hub project id} on a runner: the
// hub, which has no gh and no clone, reads (or re-runs) the project's
// GitHub Actions builds with gh in the runner's clone. Op is one of the
// GitHub* constants.
type GitHubCall struct {
	Op         string `json:"op"`
	Ref        string `json:"ref,omitempty"` // a branch or tag (runs), a commit (commit_runs) or a tag (release_url); none for push_runs
	Limit      int    `json:"limit,omitempty"`
	RunID      int64  `json:"run_id,omitempty"`
	FailedOnly bool   `json:"failed_only,omitempty"`
	// HookID and Hook are the webhook of the hook_* ops; Hook carries its
	// secret, which the runner hands gh on stdin and nowhere else.
	HookID int64              `json:"hook_id,omitempty"`
	Hook   *gitops.HookConfig `json:"hook,omitempty"`
}

const (
	GitHubRuns       = "runs"
	GitHubCommitRuns = "commit_runs"
	GitHubPushRuns   = "push_runs" // runs pushes started, on any branch or tag
	GitHubReleaseURL = "release_url"
	GitHubRerun      = "rerun"
	GitHubFailedLog  = "failed_log"
	GitHubRun        = "run" // one run, by RunID
	// The repository's webhooks (see ci.Hooks): the hub registers one so
	// GitHub tells it of workflow runs.
	GitHubHookList   = "hook_list"
	GitHubHookCreate = "hook_create"
	GitHubHookUpdate = "hook_update"
	GitHubHookDelete = "hook_delete"
	GitHubHookPing   = "hook_ping"
	// The repository's open pull requests, for drafting tasks of them
	// (model.Project.DraftPRs).
	GitHubOpenPRs = "open_prs"
)

// GitHubAnswer is the runner's answer to a GitHubCall.
type GitHubAnswer struct {
	Runs   []gitops.Run    `json:"runs,omitempty"`
	URL    string          `json:"url,omitempty"`
	Log    string          `json:"log,omitempty"`
	Run    *gitops.Run     `json:"run,omitempty"`
	Hooks  []gitops.Hook   `json:"hooks,omitempty"`
	HookID int64           `json:"hook_id,omitempty"`
	PRs    []gitops.OpenPR `json:"prs,omitempty"`
}
