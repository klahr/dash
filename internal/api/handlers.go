package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/klahr/dash/internal/agent"
	"github.com/klahr/dash/internal/auth"
	"github.com/klahr/dash/internal/ci"
	"github.com/klahr/dash/internal/dispatch"
	"github.com/klahr/dash/internal/gitops"
	"github.com/klahr/dash/internal/localrun"
	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/perm"
	"github.com/klahr/dash/internal/queue"
	"github.com/klahr/dash/internal/release"
	"github.com/klahr/dash/internal/runner"
	"github.com/klahr/dash/internal/store"
	"github.com/klahr/dash/internal/tunnel"
	"github.com/klahr/dash/internal/usage"
)

// ---------------------------------------------------------------- projects

func (s *Server) listProjects(w http.ResponseWriter, r *http.Request) {
	// Active lets the sidebar show which projects have Claude running or work
	// waiting for review; events keep it current from there. With the merging
	// tasks and Goals, the page also knows what each had been when its first
	// event after a load comes, so it can tell a change to announce.
	type item struct {
		model.Project
		Active map[string]model.TodoStatus `json:"active,omitempty"`
		Goals  map[string]model.GoalStatus `json:"goals,omitempty"` // the unfinished ones, as shown (model.Goal.ShownStatus)
	}
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	ps := sv.data.ListProjects()
	if auth.FromHub(r.Context()) {
		// The hub has its own copy of the projects it linked to this runner.
		ps = slices.DeleteFunc(ps, func(p model.Project) bool { return p.LinkedFromHub() })
	}
	out := make([]item, len(ps))
	idx := make(map[string]int, len(ps))
	for i, p := range ps {
		out[i].Project = p
		idx[p.ID] = i
	}
	// One pass over the store for all projects, not one per project.
	for _, t := range sv.data.ListTodos("", model.StatusInProgress, model.StatusReview, model.StatusMerging) {
		i, ok := idx[t.ProjectID]
		if !ok {
			continue
		}
		if out[i].Active == nil {
			out[i].Active = map[string]model.TodoStatus{}
		}
		out[i].Active[t.ID] = t.Status
	}
	for _, g := range sv.data.ListGoals("") {
		i, ok := idx[g.ProjectID]
		if !ok || g.Status == model.GoalDone {
			continue
		}
		if out[i].Goals == nil {
			out[i].Goals = map[string]model.GoalStatus{}
		}
		out[i].Goals[g.ID] = g.ShownStatus()
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getProject(w http.ResponseWriter, r *http.Request) {
	_, p, ok := s.project(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, p)
}

var colorRe = regexp.MustCompile(`^#[0-9a-f]{6}$`)

// projectRequest is the body of POST /api/projects.
type projectRequest struct {
	Name          string `json:"name"`
	Path          string `json:"path"` // optional: adopt an existing directory/repo
	DefaultBranch string `json:"default_branch"`
	RunCommand    string `json:"run_command"`
	TestCommand   string `json:"test_command"`
	// Environments are where it deploys (model.Project.Environments).
	Environments []model.Environment `json:"environments"`
	// DeployCommand and DeployRunsOn are a shorthand for one environment,
	// "production", that deploys with the command on the runners with the
	// labels (as projects were made before environments).
	DeployCommand  string   `json:"deploy_command"`
	DeployRunsOn   []string `json:"deploy_runs_on"`
	SetupCommand   string   `json:"setup_command"`
	PreviewKind    string   `json:"preview_kind"`    // "web" (default) | "terminal"
	PreviewCommand string   `json:"preview_command"` // terminal previews: runs in the worktree
	CopyFiles      []string `json:"copy_files"`
	MaxAutoFixes   *int     `json:"max_auto_fixes"`
	MaxParallel    *int     `json:"max_parallel"` // nil: model.DefaultMaxParallel; 0: no limit
	AutoPush       bool     `json:"auto_push"`
	MergeMode      string   `json:"merge_mode"`
	MaxRunMinutes  int      `json:"max_run_minutes"`
	MaxTurns       int      `json:"max_turns"`
	// GitHub names a repository (REPO or OWNER/REPO): with Clone it is
	// cloned (it must exist); without, it is created and pushed (it must not).
	GitHub       string `json:"github"`
	Clone        bool   `json:"clone"`
	GitHubPublic bool   `json:"github_public"`
	// Existing adds a repository already cloned at Path: it must be one
	// (and not a project yet), and the name defaults to its folder's.
	Existing bool `json:"existing"`
	// LocalOnly makes a new repository with no remote, in a new folder
	// (no Path, GitHub or Existing): deleting the project deletes it.
	LocalOnly bool `json:"local_only"`
	// On the hub only, which keeps no projects on its own disk: a
	// shared project is the remote (RemoteURL, or GitHub's OWNER/REPO)
	// and the runner labels it runs on (empty: "any", any runner of
	// the org); the runners with them clone it.
	RemoteURL string   `json:"remote_url"`
	RunsOn    []string `json:"runs_on"`
	// CloneURL is the URL the runners clone as it is (see
	// model.Project.CloneURL); empty, they pick it from RemoteURL.
	CloneURL string `json:"clone_url"`
	// Agent is the agent provider its tasks run on ("": DefaultAgent).
	Agent string `json:"agent"`
}

func (s *Server) createProject(w http.ResponseWriter, r *http.Request) {
	var req projectRequest
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	kind, err := checkPreviewKind(req.PreviewKind)
	if err != nil {
		writeErr(w, err)
		return
	}
	req.PreviewKind, req.PreviewCommand = kind, strings.TrimSpace(req.PreviewCommand)
	if req.Environments, err = sv.requestEnvironments(req); err != nil {
		writeErr(w, err)
		return
	}
	// The value is checked before anything is cloned or created; whether
	// pull requests are possible once the remote is known.
	if err := checkMergeMode(req.MergeMode, ""); err != nil && req.MergeMode != model.MergePR {
		writeErr(w, err)
		return
	}
	if req.DefaultBranch == "" {
		req.DefaultBranch = "main"
	}
	if s.hub() {
		p, err := sv.createHubProject(req)
		if err != nil {
			writeErr(w, err)
			return
		}
		s.Todos.Kick()
		writeJSON(w, http.StatusCreated, p)
		return
	}
	path, err := sv.prepareProjectPath(&req)
	if err != nil {
		writeErr(w, err)
		return
	}
	req.Path = path
	id := store.NewID()
	ctx := r.Context()
	if err := s.setupGitHubRemote(ctx, id, &req); err != nil {
		writeErr(w, err)
		return
	}
	req.DefaultBranch = s.adoptedBranch(ctx, id, req.Path, req.DefaultBranch)
	// Asking for pull requests is only possible when the repo already has
	// a remote; without asking, GitHub projects get them (DefaultMergeMode).
	np, err := newProjectFromRequest(req, model.Project{
		ID: id, Path: req.Path, RemoteURL: s.Git.RemoteURL(ctx, id, req.Path),
		AutoPush: req.AutoPush, LocalOnly: req.LocalOnly,
	}, s.Git.HasGh())
	if err != nil {
		writeErr(w, err)
		return
	}
	p, err := sv.data.CreateProject(np)
	if err != nil {
		writeErr(w, err)
		return
	}
	if req.Existing || req.Clone {
		p = sv.adoptFavicon(p)
	}
	writeJSON(w, http.StatusCreated, p)
}

// newProjectFromRequest is the project req asks for: base (its ID, remote
// and the fields only one kind of project has) with req's settings, their
// defaults filled in, and its merge mode checked against base's remote. gh
// is whether this Dash can open pull requests (see DefaultMergeMode).
func newProjectFromRequest(req projectRequest, base model.Project, gh bool) (model.Project, error) {
	if err := checkMergeMode(req.MergeMode, base.RemoteURL); err != nil {
		return model.Project{}, err
	}
	name, err := checkAgent(req.Agent)
	if err != nil {
		return model.Project{}, err
	}
	np := base
	setNewProjectDefaults(&np)
	np.Agent = name
	np.Name = strings.TrimSpace(req.Name)
	np.DefaultBranch = cmp.Or(req.DefaultBranch, "main")
	np.RunCommand, np.TestCommand, np.SetupCommand = req.RunCommand, req.TestCommand, req.SetupCommand
	np.PreviewKind, np.PreviewCommand = req.PreviewKind, req.PreviewCommand
	np.Environments = model.CloneEnvironments(req.Environments)
	np.CopyFiles = cleanList(req.CopyFiles)
	setClamped(&np.MaxAutoFixes, req.MaxAutoFixes, 0)
	setClamped(&np.MaxParallel, req.MaxParallel, model.MaxProjectParallel)
	np.MaxRunMinutes, np.MaxTurns = max(0, req.MaxRunMinutes), max(0, req.MaxTurns)
	np.MergeMode = np.DefaultMergeMode(gh)
	if req.MergeMode != "" && req.MergeMode != np.MergeMode {
		np.MergeMode, np.MergeModeSet = req.MergeMode, true
	}
	return np, nil
}

// setNewProjectDefaults sets the settings every new project starts with,
// however it is made (added, adopted or linked from a hub); the caller then
// sets its own.
func setNewProjectDefaults(p *model.Project) {
	p.MaxAutoFixes = model.DefaultMaxAutoFixes
	p.MaxParallel = model.DefaultMaxParallel
	p.TagFormat = release.DefaultFormat
}

// checkAgent checks that name is empty (the default agent) or a known
// provider, and returns it cleaned.
func checkAgent(name string) (string, error) {
	n, ok := model.CleanAgent(name)
	if !ok || n != "" && !agentKnown(n) {
		return "", fmt.Errorf("%w: agent must be one of %s", errBadRequest, strings.Join(agent.ProviderNames(), ", "))
	}
	return n, nil
}

// agentKnown reports whether name is one of agent.ProviderNames.
func agentKnown(name string) bool { return slices.Contains(agent.ProviderNames(), name) }

// createHubProject creates a project on the hub, which keeps none on its
// own disk: the remote and the labels of the runners that clone it.
func (sv *service) createHubProject(req projectRequest) (model.Project, error) {
	remote := strings.TrimSpace(req.RemoteURL)
	if gh := strings.Trim(strings.TrimSpace(req.GitHub), "/"); remote == "" && strings.Count(gh, "/") == 1 {
		remote = "https://github.com/" + strings.TrimSuffix(gh, ".git") + ".git"
	}
	if req.Path != "" || req.Existing || remote == "" {
		return model.Project{}, sv.hubHasNoProjects()
	}
	if err := gitops.CheckRemote(remote); err != nil {
		return model.Project{}, fmt.Errorf("%w: %w", errBadRequest, err)
	}
	cloneURL, err := checkCloneURL(req.CloneURL)
	if err != nil {
		return model.Project{}, err
	}
	if strings.TrimSpace(req.Name) == "" {
		return model.Project{}, fmt.Errorf("%w: name is required", errBadRequest)
	}
	base := model.Project{ID: store.NewID(), OrgID: sv.c.Org, RemoteURL: remote, CloneURL: cloneURL}
	runsOn := req.RunsOn
	if len(runsOn) == 0 {
		runsOn = []string{model.LabelAny}
	}
	if base.RunsOn, err = sv.checkRunsOn(base, runsOn); err != nil {
		return model.Project{}, err
	}
	np, err := newProjectFromRequest(req, base, false)
	if err != nil {
		return model.Project{}, err
	}
	// Who set its commands: a runner runs them only if they are approved
	// for it (model.Project.CommandApproved).
	sv.recordCommands(&np, model.Project{}, projectUpdate{RunCommand: &np.RunCommand, TestCommand: &np.TestCommand,
		Environments: &np.Environments, SetupCommand: &np.SetupCommand, PreviewCommand: &np.PreviewCommand})
	return sv.data.CreateProject(np)
}

// recordCommands records in p, a hub's project, who set the commands req
// sends (model.Project.CommandsBy): a command that changed from cur's is
// the caller's now; one sent unchanged is approved by them for their own
// runners (an org admin's for all of them). A command no one recorded
// (from before) stays as it is. The environments are the deploy command
// (model.DeployScripts): changing one, or the labels it runs on, changes it.
func (sv *service) recordCommands(p *model.Project, cur model.Project, req projectUpdate) {
	if !sv.s.hub() || sv.c.User == 0 {
		return
	}
	sent := map[string]*string{model.CmdRun: req.RunCommand, model.CmdTest: req.TestCommand, model.CmdDeploy: req.deployScripts(),
		model.CmdSetup: req.SetupCommand, model.CmdPreview: req.PreviewCommand, model.CmdScreenshot: req.screenshotCommand()}
	admin, name := sv.s.orgAdmin(sv.c), sv.s.username(sv.c.User)
	out := maps.Clone(cur.CommandsBy)
	for _, kind := range model.CommandKinds {
		v := sent[kind]
		if v == nil {
			continue
		}
		changed := strings.TrimSpace(*v) != strings.TrimSpace(cur.Command(kind))
		by, known := out[kind]
		switch {
		case strings.TrimSpace(*v) == "":
			delete(out, kind) // none: nothing to approve
		case changed || known: // unchanged and not known: from before, approved as it is
			if out == nil {
				out = map[string]model.CommandSetter{}
			}
			out[kind] = by.Saved(sv.c.User, name, admin, changed)
		}
	}
	if len(out) == 0 {
		out = nil
	}
	p.CommandsBy = out
}

// prepareProjectPath checks where a new local project goes and returns its
// folder: req.Path, an existing clone, or a new folder named after it. It
// fills in req.Name from an existing clone's folder.
func (sv *service) prepareProjectPath(req *projectRequest) (string, error) {
	req.Path = strings.TrimSpace(req.Path)
	if req.LocalOnly && (req.Path != "" || req.Existing || strings.TrimSpace(req.GitHub) != "") {
		return "", fmt.Errorf("%w: a local-only project is a new repository in a new folder: no path, existing clone or GitHub", errBadRequest)
	}
	if req.Existing {
		if req.Path == "" {
			return "", fmt.Errorf("%w: the path of the existing clone is required", errBadRequest)
		}
		if strings.TrimSpace(req.GitHub) != "" {
			return "", fmt.Errorf("%w: an existing clone keeps its own remote; leave GitHub empty", errBadRequest)
		}
		if strings.TrimSpace(req.Name) == "" {
			req.Name = filepath.Base(store.CleanPath(req.Path))
		}
	}
	if strings.TrimSpace(req.Name) == "" {
		return "", fmt.Errorf("%w: name is required", errBadRequest)
	}
	newFolder := req.Path == ""
	path, err := sv.projectPath(req.Name, req.Path)
	if err != nil {
		return "", err
	}
	if newFolder && !emptyOrMissing(path) {
		// A folder named after the project is made for it: never one that
		// holds something else (another project's clone, say), which
		// deleting this project with its folder would take along.
		return "", fmt.Errorf("%w: %s already exists; pick another name, or add it as an existing clone", errBadRequest, path)
	}
	if req.Existing {
		if err := sv.checkExistingRepo(path); err != nil {
			return "", err
		}
	}
	return path, nil
}

// setupGitHubRemote makes req.Path a repository: cloned from GitHub (with
// Clone), or initialized and, given a GitHub name, pushed to a new
// repository there.
func (s *Server) setupGitHubRemote(ctx context.Context, id string, req *projectRequest) error {
	req.GitHub = strings.TrimSpace(req.GitHub)
	createRemote := false
	if req.GitHub != "" {
		gh, exists, err := s.Git.LookupGitHubRepo(ctx, req.GitHub)
		switch {
		case err != nil:
			return err
		case exists && !req.Clone:
			return fmt.Errorf("%w: %s already exists on GitHub; clone it instead", errBadRequest, gh.Name)
		case !exists && req.Clone:
			return fmt.Errorf("%w: %s not found on GitHub", errBadRequest, req.GitHub)
		case exists:
			if err := s.Git.CloneGitHubRepo(ctx, id, gh.Name, req.Path); err != nil {
				return fmt.Errorf("%w: %w", errBadRequest, err)
			}
		default:
			if s.Git.RemoteURL(ctx, id, req.Path) != "" {
				return fmt.Errorf("%w: %s already has an origin remote", errBadRequest, req.Path)
			}
			createRemote = true
		}
	}
	if err := s.Git.InitRepo(ctx, id, req.Path, req.DefaultBranch); err != nil {
		return err
	}
	if createRemote {
		if _, err := s.Git.CreateGitHubRepo(ctx, id, req.Path, req.GitHub, !req.GitHubPublic); err != nil {
			return err
		}
	}
	return nil
}

// checkPreviewKind validates a project's preview_kind and returns it as
// stored: "" for web previews (the default), model.PreviewTerminal.
// Terminal previews need no run_command; web ones do, when started.
func checkPreviewKind(k string) (string, error) {
	switch normPreviewKind(k) {
	case model.PreviewWeb:
		return "", nil
	case model.PreviewTerminal:
		return model.PreviewTerminal, nil
	}
	return "", fmt.Errorf("%w: preview_kind must be %q or %q", errBadRequest, model.PreviewWeb, model.PreviewTerminal)
}

// normPreviewKind is k with "" meaning web.
func normPreviewKind(k string) string {
	k = strings.ToLower(strings.TrimSpace(k))
	if k == "" {
		return model.PreviewWeb
	}
	return k
}

// maxTaskInstructions caps a project's extra instructions for Claude: they
// go on every task's command line.
const maxTaskInstructions = 32 << 10

// projectUpdate is a change to a project's settings; nil fields stay.
type projectUpdate struct {
	Name        *string `json:"name"`
	RunCommand  *string `json:"run_command"`
	TestCommand *string `json:"test_command"`
	// Environments replace the project's environments (model.Environment):
	// where it deploys, how, and on which runners.
	Environments *[]model.Environment `json:"environments"`
	SetupCommand *string              `json:"setup_command"`
	// PreviewKind is "web" (run_command, proxied) or "terminal"
	// (preview_command, or a shell, in a terminal in the worktree).
	PreviewKind    *string   `json:"preview_kind"`
	PreviewCommand *string   `json:"preview_command"`
	CopyFiles      *[]string `json:"copy_files"`
	AllowedTools   *[]string `json:"allowed_tools"`
	ChatMode       *string   `json:"chat_permission_mode"`
	ReviewPrompt   *string   `json:"review_prompt"`
	Instructions   *string   `json:"task_instructions"`
	MaxAutoFixes   *int      `json:"max_auto_fixes"`
	AutoPush       *bool     `json:"auto_push"`
	AutoApprove    *bool     `json:"auto_approve"`
	// AutoApproveRules replace model.Project.AutoApproveRules.
	AutoApproveRules *model.AutoApproveRules `json:"auto_approve_rules"`
	CloseNoChanges   *bool                   `json:"close_no_changes"`
	// ClearMergedZone is model.Project.ClearMergedZone: an IANA time zone
	// turns the daily clearing of merged tasks on, "" turns it off.
	ClearMergedZone *string `json:"clear_merged_zone"`
	MergeMode       *string `json:"merge_mode"`
	MergeMethod     *string `json:"merge_method"`
	MergeBatch      *int    `json:"merge_batch"`
	// MergeTests is model.Project.MergeTests: "short" or "" (full).
	MergeTests    *string `json:"merge_tests"`
	InvestigateCI *bool   `json:"investigate_ci"`
	// DraftPRs is model.Project.DraftPRs: "deps", "people", "both" or "" (off).
	DraftPRs *string `json:"draft_prs"`
	// CommitPreviews is model.Project.CommitPreviews.
	CommitPreviews *bool `json:"commit_previews"`
	// LiveEditModel and LiveEditRestart are model.Project's.
	LiveEditModel   *string `json:"live_edit_model"`
	LiveEditRestart *bool   `json:"live_edit_restart"`
	MaxRunMinutes   *int    `json:"max_run_minutes"`
	// TestTimeout is model.Project.TestTimeoutMinutes (0: the default).
	TestTimeout *int `json:"test_timeout_minutes"`
	MaxTurns    *int `json:"max_turns"`
	MaxParallel *int `json:"max_parallel"`
	// MaxPerRunner is model.Project.MaxPerRunner (0: no cap).
	MaxPerRunner *int `json:"max_per_runner"`
	// PreferWait is model.Project.PreferWait, in minutes (0: the default).
	PreferWait *int    `json:"prefer_wait"`
	Color      *string `json:"color"`
	// ColorButtons is model.Project.ColorButtons.
	ColorButtons *bool   `json:"color_buttons"`
	Icon         *string `json:"icon"`
	TagFormat    *string `json:"tag_format"`
	// CloneURL is the hub's project's model.Project.CloneURL ("" clears
	// it). Runners that cloned the project already keep their origin.
	CloneURL *string `json:"clone_url"`
	// RunsOn are the runner labels the project runs on (replaces them; []
	// runs it on no runner). See model.Project.RunsOn.
	RunsOn *[]string `json:"runs_on"`
	// Agent is the agent provider its tasks run on ("": Claude Code). On
	// a hub they go only to runners that have it. See model.Project.Agent.
	Agent *string `json:"agent"`
	// AgentFallback are the agents its tasks fall back to, in order, when
	// no runner has Agent ready (replaces them; []: none). See
	// model.Project.AgentFallback.
	AgentFallback *[]string `json:"agent_fallback"`

	// Screenshots replace model.Project.Screenshots (its setup command is
	// a command like the others: model.CmdScreenshot).
	Screenshots *model.ScreenshotSettings `json:"screenshots"`
	// Spending replaces the project's spending caps (all 0: none); see
	// spending.go.
	Spending *model.Spending `json:"spending"`
}

func (s *Server) updateProject(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	var req projectUpdate
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	p, err := sv.updateProject(r.Context(), r.PathValue("pid"), req)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

// checkCommandChange refuses, on the hub, a change to the commands Dash
// runs in a shell on the project's runners (run, test, deploy, setup,
// preview), or to the labels the deploy command runs on (which pick the
// runner it runs on), unless the caller is an org admin or owns every
// runner they would run on: they run as that runner's owner, on its
// computer, and a shell there is its owner's alone (see hubTerminal).
// Sending a command unchanged is fine, as the settings form does.
func (sv *service) checkCommandChange(cur model.Project, req projectUpdate, runners []tunnel.Runner) error {
	if !sv.s.hub() || len(runners) == 0 || sv.s.orgAdmin(sv.c) {
		return nil
	}
	changed := func(v *string, was string) bool { return v != nil && strings.TrimSpace(*v) != strings.TrimSpace(was) }
	if !changed(req.RunCommand, cur.RunCommand) && !changed(req.TestCommand, cur.TestCommand) &&
		!changed(req.deployScripts(), cur.Command(model.CmdDeploy)) && !changed(req.SetupCommand, cur.SetupCommand) &&
		!changed(req.PreviewCommand, cur.PreviewCommand) && !changed(req.screenshotCommand(), cur.Command(model.CmdScreenshot)) {
		return nil
	}
	for _, run := range runners {
		if !ownedBy(run, sv.c) {
			return fmt.Errorf("%w: only an org admin, or the owner of every runner the project runs on, can change its commands (they run on %s as the user who registered it)", errForbidden, run.Name)
		}
	}
	return nil
}

// updateProject changes a project's settings, for PATCH /api/projects/{pid}
// and the update_project tool.
func (sv *service) updateProject(ctx context.Context, id string, req projectUpdate) (model.Project, error) {
	if err := sv.normalizeProjectUpdate(ctx, &req); err != nil {
		return model.Project{}, err
	}
	cur, err := sv.data.GetProject(id)
	if err != nil {
		return cur, err
	}
	remote, gh := sv.currentRemote(ctx, cur)
	runsOn := cur.RunsOn
	if req.RunsOn != nil {
		withRemote := cur
		withRemote.RemoteURL = remote
		if runsOn, err = sv.checkRunsOn(withRemote, *req.RunsOn); err != nil {
			return cur, err
		}
	}
	next := cur
	next.RunsOn = runsOn
	if req.Agent != nil && *req.Agent != cur.Agent || req.AgentFallback != nil && !slices.Equal(*req.AgentFallback, cur.AgentFallback) {
		// Another agent may send its work to other runners: as for labels.
		if req.Agent != nil {
			next.Agent = *req.Agent
		}
		if req.AgentFallback != nil {
			next.AgentFallback = *req.AgentFallback
		}
		withRemote := next
		withRemote.RemoteURL = remote
		if err := sv.checkNewRunners(cur, withRemote); err != nil {
			return cur, err
		}
	}
	runners := sv.s.projectRunners(next)
	if err := sv.checkCommandChange(cur, req, runners); err != nil {
		return cur, err
	}
	var gone []string
	for _, r := range sv.s.projectRunners(cur) {
		if !slices.ContainsFunc(runners, func(x tunnel.Runner) bool { return x.ID == r.ID }) {
			gone = append(gone, r.ID)
		}
	}
	if err := sv.checkUnlink(cur, gone); err != nil {
		return cur, err
	}
	var envsBefore []model.Environment
	p, err := sv.data.UpdateProject(id, func(p *model.Project) error {
		before := *p
		if req.Environments != nil {
			// Each environment says who may change it (deploypolicy.go).
			if err := sv.s.checkEnvSettings(sv.c, before.Environments, *req.Environments); err != nil {
				return err
			}
			envsBefore = model.CloneEnvironments(before.Environments)
		}
		if err := applyProjectUpdate(p, req, remote, runsOn, gh); err != nil {
			return err
		}
		sv.recordCommands(p, before, req)
		if p.InvestigatesCI() && !before.InvestigatesCI() && sv.c.User > 0 {
			p.CIBy = sv.c.User // who turned on fixing failed builds: those fixes are their work
		}
		return nil
	})
	if err != nil {
		return p, err
	}
	if req.Environments != nil && !sv.c.Machine {
		sv.s.recordEnvChanges(sv.c, p.ID, envsBefore, p.Environments)
	}
	sv.s.unlinkLater([]model.Project{p}, gone)
	if req.RunsOn != nil || req.Agent != nil || req.AgentFallback != nil {
		sv.s.Todos.Kick() // queued tasks may go elsewhere now
	}
	if req.Spending != nil {
		sv.s.Todos.SpendingChanged(p.ID) // a raised cap lets held tasks start
		if np, err := sv.data.GetProject(p.ID); err == nil {
			p = np
		}
	}
	return p, nil
}

// normalizeProjectUpdate checks the fields of req that need it and puts
// them in their stored form (trimmed, lower case, canonical).
func (sv *service) normalizeProjectUpdate(ctx context.Context, req *projectUpdate) error {
	if req.Name != nil {
		// The name shown in the project lists; the folder keeps its name.
		*req.Name = strings.TrimSpace(*req.Name)
		if *req.Name == "" {
			return fmt.Errorf("%w: name is required", errBadRequest)
		}
	}
	if req.Agent != nil {
		name, err := checkAgent(*req.Agent)
		if err != nil {
			return err
		}
		*req.Agent = name
	}
	if req.AgentFallback != nil {
		names, ok := model.CleanAgentFallback("", *req.AgentFallback)
		if !ok {
			return fmt.Errorf("%w: agent_fallback takes up to %d agents of %s", errBadRequest, model.MaxAgentFallback, strings.Join(agent.ProviderNames(), ", "))
		}
		for _, n := range names {
			if !agentKnown(n) {
				return fmt.Errorf("%w: agent_fallback: agent must be one of %s", errBadRequest, strings.Join(agent.ProviderNames(), ", "))
			}
		}
		if names == nil {
			names = []string{}
		}
		*req.AgentFallback = names
	}
	if req.ChatMode != nil {
		switch *req.ChatMode {
		case "", model.ChatModeAuto, model.ChatModeAcceptEdits:
		default:
			return fmt.Errorf("%w: chat_permission_mode must be \"\", %q or %q", errBadRequest, model.ChatModeAuto, model.ChatModeAcceptEdits)
		}
	}
	if req.Spending != nil {
		if err := req.Spending.Check(); err != nil {
			return fmt.Errorf("%w: %v", errBadRequest, err)
		}
	}
	if req.PreviewKind != nil {
		k, err := checkPreviewKind(*req.PreviewKind)
		if err != nil {
			return err
		}
		req.PreviewKind = &k
	}
	if req.ClearMergedZone != nil {
		z := strings.TrimSpace(*req.ClearMergedZone)
		if _, err := time.LoadLocation(z); z != "" && (err != nil || strings.EqualFold(z, "local")) {
			return fmt.Errorf("%w: unknown time zone %q (use a name such as Europe/Stockholm)", errBadRequest, z)
		}
		req.ClearMergedZone = &z
	}
	if req.AutoApproveRules != nil {
		r, err := req.AutoApproveRules.Clean()
		if err != nil {
			return fmt.Errorf("%w: auto_approve_rules: %v", errBadRequest, err)
		}
		req.AutoApproveRules = &r
	}
	if err := checkScreenshotSettings(req.Screenshots); err != nil {
		return err
	}
	if req.Instructions != nil && len(*req.Instructions) > maxTaskInstructions {
		return fmt.Errorf("%w: task_instructions is longer than %d KiB", errBadRequest, maxTaskInstructions>>10)
	}
	if req.Color != nil {
		*req.Color = strings.ToLower(strings.TrimSpace(*req.Color))
		if *req.Color != "" && !colorRe.MatchString(*req.Color) {
			return fmt.Errorf("%w: color must look like #3a7bd5", errBadRequest)
		}
	}
	if req.Icon != nil && *req.Icon != "" {
		if _, err := sv.iconUpload(*req.Icon); err != nil {
			return fmt.Errorf("%w: icon must be an uploaded image", errBadRequest)
		}
	}
	if req.TagFormat != nil {
		f, err := sv.s.checkTagFormat(ctx, strings.TrimSpace(*req.TagFormat))
		if err != nil {
			return err
		}
		*req.TagFormat = f.String()
	}
	if req.Environments != nil {
		envs, err := sv.checkEnvironments(*req.Environments)
		if err != nil {
			return err
		}
		req.Environments = &envs
	}
	if req.CloneURL != nil {
		if !sv.s.hub() {
			return fmt.Errorf("%w: clone_url is a hub's project's setting", errBadRequest)
		}
		u, err := checkCloneURL(*req.CloneURL)
		if err != nil {
			return err
		}
		req.CloneURL = &u
	}
	if req.LiveEditModel != nil {
		m, err := model.CleanModel(*req.LiveEditModel)
		if err != nil {
			return fmt.Errorf("%w: live edit model: %v", errBadRequest, err)
		}
		*req.LiveEditModel = m
	}
	if m := req.MergeMethod; m != nil && *m != "" && !gitops.ValidMergeMethod(*m) {
		return fmt.Errorf("%w: merge_method must be \"squash\", \"merge\", \"rebase\" or \"\" (the repository's default)", errBadRequest)
	}
	return nil
}

// currentRemote is cur's origin as it is now, and whether gh is here. The
// hub has no checkout to look in, so it keeps the stored one (and no gh).
func (sv *service) currentRemote(ctx context.Context, cur model.Project) (remote string, gh bool) {
	if sv.s.hub() {
		return cur.RemoteURL, false
	}
	// Pick up an origin added since.
	remote = sv.s.Git.RemoteURL(ctx, cur.ID, cur.Path)
	if remote == "" && cur.OnRunners() {
		remote = cur.RemoteURL // the checkout may be gone; the runners have theirs
	}
	return remote, sv.s.Git.HasGh()
}

// applyProjectUpdate sets p's fields from req (already normalized), with
// its origin remote, the runner labels it runs on and whether gh is here.
func applyProjectUpdate(p *model.Project, req projectUpdate, remote string, runsOn []string, gh bool) error {
	p.RemoteURL = remote
	set(&p.Name, req.Name)
	set(&p.RunCommand, req.RunCommand)
	set(&p.TestCommand, req.TestCommand)
	if req.Environments != nil {
		p.Environments = model.CloneEnvironments(*req.Environments)
	}
	set(&p.SetupCommand, req.SetupCommand)
	set(&p.PreviewKind, req.PreviewKind)
	if req.PreviewCommand != nil {
		p.PreviewCommand = strings.TrimSpace(*req.PreviewCommand)
	}
	set(&p.AutoPush, req.AutoPush)
	p.SetAutoApprove(req.AutoApprove, req.AutoApproveRules, time.Now())
	set(&p.CloseNoChanges, req.CloseNoChanges)
	set(&p.ClearMergedZone, req.ClearMergedZone)
	set(&p.Color, req.Color)
	set(&p.Icon, req.Icon)
	set(&p.ChatPermissionMode, req.ChatMode)
	set(&p.Agent, req.Agent)
	set(&p.AgentFallback, req.AgentFallback)
	// Its agent is never its own fallback, nor another way to run it
	// (Claude Code over ACP for Claude Code).
	p.AgentFallback, _ = model.CleanAgentFallback(p.Agent, p.AgentFallback)
	if p.AgentFallback != nil {
		p.AgentFallback = agent.FallbacksFor(p.Agent, p.AgentFallback)
	}
	set(&p.ReviewPrompt, req.ReviewPrompt)
	if req.Instructions != nil {
		p.TaskInstructions = strings.TrimSpace(*req.Instructions)
	}
	set(&p.TagFormat, req.TagFormat)
	set(&p.CloneURL, req.CloneURL)
	if req.CopyFiles != nil {
		p.CopyFiles = cleanList(*req.CopyFiles)
	}
	if req.AllowedTools != nil {
		p.AllowedTools = cleanList(*req.AllowedTools)
	}
	setClamped(&p.MaxAutoFixes, req.MaxAutoFixes, 0)
	setClamped(&p.MaxRunMinutes, req.MaxRunMinutes, 0)
	setClamped(&p.TestTimeoutMinutes, req.TestTimeout, model.MaxTestTimeoutMinutes)
	setClamped(&p.MergeBatch, req.MergeBatch, model.MaxMergeBatch)
	if req.MergeTests != nil {
		p.MergeTests = model.CleanMergeTests(*req.MergeTests)
	}
	setClamped(&p.MaxTurns, req.MaxTurns, 0)
	setClamped(&p.MaxParallel, req.MaxParallel, model.MaxProjectParallel)
	setClamped(&p.MaxPerRunner, req.MaxPerRunner, model.MaxProjectParallel)
	setClamped(&p.PreferWait, req.PreferWait, model.MaxPreferWaitMinutes)
	setPtr(&p.InvestigateCI, req.InvestigateCI)
	if req.DraftPRs != nil {
		p.DraftPRs = model.CleanDraftPRs(*req.DraftPRs)
	}
	setPtr(&p.ColorButtons, req.ColorButtons)
	setPtr(&p.CommitPreviews, req.CommitPreviews)
	set(&p.LiveEditModel, req.LiveEditModel)
	set(&p.LiveEditRestart, req.LiveEditRestart)
	if req.Screenshots != nil {
		p.Screenshots = cleanScreenshotSettings(req.Screenshots)
	}
	if req.Spending != nil {
		applySpending(p, *req.Spending)
	}
	if req.MergeMode != nil {
		if err := applyMergeMode(p, *req.MergeMode); err != nil {
			return err
		}
	}
	set(&p.MergeMethod, req.MergeMethod)
	p.RunsOn = runsOn
	if !p.MergeModeSet && p.HubProjectID == "" {
		// The default follows the remote and the runners; a runner's
		// clone lands the way its hub says.
		p.MergeMode = p.DefaultMergeMode(gh)
	}
	if len(runsOn) > 0 {
		// The runners push to origin themselves (see
		// model.Project.LandsOnOrigin); the hub doesn't push.
		p.AutoPush = false
	}
	return nil
}

// applyMergeMode sets the merge mode the user chose ("" is local) on p,
// marking it as their choice when it differs from what p had.
func applyMergeMode(p *model.Project, mode string) error {
	if err := checkMergeMode(mode, p.RemoteURL); err != nil {
		return err
	}
	if mode == "" {
		mode = model.MergeLocal
	}
	if cur := p.MergeMode; mode != cur && (cur != "" || mode != model.MergeLocal) {
		p.MergeModeSet = true // the user's choice, kept from now on
	}
	p.MergeMode = mode
	return nil
}

func checkMergeMode(mode, remote string) error {
	switch mode {
	case "", model.MergeLocal:
		return nil
	case model.MergePR:
		if remote == "" {
			return fmt.Errorf("%w: pull requests need a GitHub repository; create or connect one first", errBadRequest)
		}
		return nil
	}
	return fmt.Errorf("%w: merge_mode must be \"local\" or \"pr\"", errBadRequest)
}

// deleteProject removes a project from Dash after the user re-enters the
// password. Optionally its folder goes too, and its GitHub repository; the
// GitHub one first, so a gh failure leaves everything else as it was.
func (s *Server) deleteProject(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Password     string `json:"password"`
		DeleteFiles  bool   `json:"delete_files"`
		DeleteGitHub bool   `json:"delete_github"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	if err := s.Auth.ConfirmPassword(r, req.Password); err != nil {
		writeErr(w, err)
		return
	}
	p, err := sv.data.GetProject(r.PathValue("pid"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if queue.Busy(sv.data.ListTodos(p.ID)) {
		writeErr(w, queue.ErrProjectBusy)
		return
	}
	// A local-only project's folder is the project: it goes with it.
	req.DeleteFiles = req.DeleteFiles || p.LocalOnly
	if s.hub() && (req.DeleteFiles || req.DeleteGitHub) {
		// The hub keeps no files of its projects, and runs no gh.
		writeErr(w, fmt.Errorf("%w: the hub only forgets the project: its clones stay on the runners, and its GitHub repository on GitHub", errBadRequest))
		return
	}
	if req.DeleteGitHub {
		remote := s.Git.RemoteURL(r.Context(), p.ID, p.Path)
		if remote == "" {
			remote = p.RemoteURL
		}
		if remote == "" {
			writeErr(w, fmt.Errorf("%w: the project has no GitHub repository", errBadRequest))
			return
		}
		if err := s.Git.DeleteGitHubRepo(r.Context(), p.ID, p.Path, remote); err != nil {
			if ce := (*gitops.CmdError)(nil); errors.As(err, &ce) && strings.Contains(ce.Output, "delete_repo") {
				err = fmt.Errorf("%w (run: gh auth refresh -h github.com -s delete_repo)", err)
			}
			writeErr(w, err)
			return
		}
	}
	if s.GitHubHooks != nil {
		// While the project and its runner are still there to delete it with.
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		s.GitHubHooks.Remove(ctx, p)
		cancel()
	}
	if s.Procs != nil && !s.hub() {
		for _, proc := range s.Procs.List(p.ID) {
			_ = s.Procs.Stop(proc.ID)
		}
	}
	todos, err := s.Merges.DeleteProject(r.Context(), p.ID, req.DeleteFiles)
	for _, t := range todos {
		if s.Perms != nil {
			s.Perms.Forget(t.ID)
		}
		s.Todos.Log.Remove(t.ID)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) pushProject(w http.ResponseWriter, r *http.Request) {
	sv, p, ok := s.project(w, r)
	if !ok {
		return
	}
	if url := s.Git.RemoteURL(r.Context(), p.ID, p.Path); url != p.RemoteURL {
		p, _ = sv.data.UpdateProject(p.ID, func(x *model.Project) error { x.RemoteURL = url; return nil })
	}
	if p.RemoteURL == "" {
		writeErr(w, fmt.Errorf("%w: project has no remote; create one via /github first", errBadRequest))
		return
	}
	if err := s.Merges.PushDefault(r.Context(), p); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"pushed": p.Base()})
}

// remoteStatus reports how the default branch compares with origin's and
// marks the project as selected, so it's fetched every minute. With fetch it
// also fetches now, in the background: the result arrives as a
// remote.updated event; ?force=1 fetches even while backing off after failures.
// ?wait=1 fetches now (backoff or not) and answers once the fetch is done.
func (s *Server) remoteStatus(fetch bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		_, p, ok := s.project(w, r)
		if !ok {
			return
		}
		q := r.URL.Query()
		if fetch && q.Get("wait") == "1" { // History's Refresh: fetch now and answer once it is done
			writeJSON(w, http.StatusOK, s.Merges.Remote.FetchNow(r.Context(), p))
			return
		}
		writeJSON(w, http.StatusOK, s.Merges.Remote.Select(r.Context(), p, fetch, q.Get("force") == "1"))
	}
}

// pullRemote handles POST /api/projects/{pid}/remote/pull: fetch origin and
// fast-forward the default branch, and the project's folder with it, only
// if that is a fast-forward of a clean checkout; otherwise 409 says why and
// nothing changes. On a hub, ?runner= names the runner whose checkout to
// pull (see viaRunner).
func (s *Server) pullRemote(w http.ResponseWriter, r *http.Request) {
	_, p, ok := s.project(w, r)
	if !ok {
		return
	}
	moved, err := s.Merges.Remote.Pull(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"moved": moved, "remote": s.Merges.Remote.Status(p)})
}

// listCheckouts handles GET /api/projects/{pid}/checkouts: the checkouts of
// the project that are behind origin. On a hub, the runners' as they last
// reported them; elsewhere this Dash's own, if it is.
func (s *Server) listCheckouts(w http.ResponseWriter, r *http.Request) {
	_, p, ok := s.project(w, r)
	if !ok {
		return
	}
	out := []model.Checkout{}
	switch {
	case s.Dispatch != nil:
		out = s.Dispatch.Checkouts(p.ID)
	case s.Merges != nil && s.Merges.Remote != nil:
		if st := s.Merges.Remote.Status(p); st.Enabled && st.Behind > 0 {
			out = append(out, model.Checkout{Branch: st.Branch, Behind: st.Behind, Ahead: st.Ahead, Stuck: st.Stuck, DashOwned: p.DashOwnsCheckout()})
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// unpushed counts the default branch's commits (merged todos) origin doesn't have yet.
func (s *Server) unpushed(w http.ResponseWriter, r *http.Request) {
	_, p, ok := s.project(w, r)
	if !ok {
		return
	}
	n, todos := 0, []string{}
	if p.RemoteURL != "" {
		n, _ = s.Git.Unpushed(r.Context(), p.ID, p.Path, p.Base())
		if ids, err := s.Git.UnpushedTodos(r.Context(), p.ID, p.Path, p.Base()); err == nil && ids != nil {
			todos = ids
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"count": n, "todos": todos})
}

func (s *Server) gitGraph(w http.ResponseWriter, r *http.Request) {
	_, p, ok := s.project(w, r)
	if !ok {
		return
	}
	commits, err := s.Git.Graph(r.Context(), p.ID, p.Path, p.Base(), 500)
	if err != nil {
		writeErr(w, err)
		return
	}
	s.fetchTagsSoon(p)
	writeJSON(w, http.StatusOK, map[string]any{"branch": p.Base(), "commits": commits})
}

// ---------------------------------------------------------------- todos

func (s *Server) listTodos(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	var statuses []model.TodoStatus
	if st := r.URL.Query().Get("status"); st != "" {
		for _, x := range strings.Split(st, ",") {
			statuses = append(statuses, model.TodoStatus(x))
		}
	}
	if _, err := sv.data.GetProject(r.PathValue("pid")); err != nil {
		writeErr(w, err)
		return
	}
	ts := sv.data.ListTodos(r.PathValue("pid"), statuses...)
	if tag := strings.TrimSpace(r.URL.Query().Get("tag")); tag != "" { // ?tag= keeps the tasks with that tag
		ts = slices.DeleteFunc(ts, func(t model.Todo) bool {
			return !slices.ContainsFunc(t.Tags, func(x string) bool { return strings.EqualFold(x, tag) })
		})
	}
	writeJSON(w, http.StatusOK, nonNil(ts))
}

func (s *Server) createTodo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title       string            `json:"title"`
		Prompt      string            `json:"prompt"`
		Priority    mcptools.Priority `json:"priority"`    // a number or "none", "high", "urgent"; null or absent: unprioritised
		Enqueue     bool              `json:"enqueue"`     // skip Draft
		Attachments []string          `json:"attachments"` // upload ids
		DependsOn   []string          `json:"depends_on"`  // todo ids that must be merged first
		BuildsOn    string            `json:"builds_on"`   // todo id whose Claude session the first run continues
		Model       string            `json:"model"`       // claude --model; empty: the default
		RunOn       string            `json:"run_on"`      // a runner id, on a hub; empty: any of the project's
		Prefers     []string          `json:"prefers"`     // runner labels it would rather run on (model.Todo.Prefers)
		PreferWait  int               `json:"prefer_wait"` // minutes it waits for them; 0: the project's
		Tags        []string          `json:"tags"`        // short labels
		ParentID    string            `json:"parent_id"`   // the parent task it is grouped under
		Kind        string            `json:"kind"`        // "parent": a parent task, which never runs
	}
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if strings.TrimSpace(req.Title) == "" && strings.TrimSpace(req.Prompt) == "" {
		writeErr(w, fmt.Errorf("%w: title or prompt is required", errBadRequest))
		return
	}
	atts, err := sv.attachments(req.Attachments)
	if err != nil {
		writeErr(w, err)
		return
	}
	t, err := sv.addTodo(model.Todo{
		ProjectID: r.PathValue("pid"), Title: req.Title, Prompt: req.Prompt, Priority: req.Priority.Value,
		Attachments: atts, DependsOn: req.DependsOn, BuildsOn: req.BuildsOn, Model: req.Model, RunOn: req.RunOn, Tags: req.Tags,
		ParentID: req.ParentID, Kind: req.Kind, Prefers: req.Prefers, PreferWait: req.PreferWait,
	}, req.Enqueue)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

// refinePrompt rewrites instructions (often pasted from a chat answer) into a
// cleaner prompt; the form shows the result and nothing is stored.
func (s *Server) refinePrompt(w http.ResponseWriter, r *http.Request) {
	s.promptCall(w, r, func(ctx context.Context, sv *service, prompt string) (any, error) {
		out, err := sv.refine(ctx, prompt)
		return map[string]string{"prompt": out}, err
	})
}

// splitPrompt proposes how to split a large task into smaller todos; the
// form shows the parts to edit and confirm, and nothing is stored.
func (s *Server) splitPrompt(w http.ResponseWriter, r *http.Request) {
	s.promptCall(w, r, func(ctx context.Context, sv *service, prompt string) (any, error) {
		parts, err := sv.split(ctx, prompt)
		return map[string]any{"parts": parts}, err
	})
}

// promptCall answers a request with {"prompt": …} in its body by asking
// Claude: do's answer, or an error (503 when Claude isn't available, see
// writeClaudeErr).
func (s *Server) promptCall(w http.ResponseWriter, r *http.Request, do func(context.Context, *service, string) (any, error)) {
	var req struct {
		Prompt string `json:"prompt"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if strings.TrimSpace(req.Prompt) == "" {
		writeErr(w, fmt.Errorf("%w: prompt is required", errBadRequest))
		return
	}
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	out, err := do(r.Context(), sv, req.Prompt)
	if err != nil {
		writeClaudeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) retestTodo(w http.ResponseWriter, r *http.Request) {
	sv, t, ok := s.todo(w, r)
	if !ok {
		return
	}
	if err := sv.runTests(r.Context(), t, false); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// duplicateTodo copies a todo's instructions into a new draft.
func (s *Server) duplicateTodo(w http.ResponseWriter, r *http.Request) {
	sv, src, ok := s.todo(w, r)
	if !ok {
		return
	}
	if src.IsParent() {
		writeErr(w, fmt.Errorf("%w: a parent can't be duplicated", errBadRequest))
		return
	}
	title := src.Title
	if title != "" {
		title += " (copy)"
	}
	t, err := sv.data.CreateTodo(model.Todo{ProjectID: src.ProjectID, CreatedBy: sv.c.author(), Title: title, Prompt: src.Prompt,
		Priority: src.Priority, Attachments: src.Attachments, Edits: src.Edits, DependsOn: src.DependsOn, BuildsOn: src.BuildsOn, Model: src.Model, RunOn: src.RunOn, Prefers: src.Prefers, PreferWait: src.PreferWait,
		Tags: src.Tags, ParentID: openParent(sv, src.ParentID)})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

// openParent is parentID when it is an open parent (a copy of its child
// goes under it too), else "".
func openParent(sv *service, parentID string) string {
	if parentID == "" {
		return ""
	}
	if p, err := sv.data.GetTodo(parentID); err == nil && p.IsParent() && p.Status == model.StatusDraft {
		return parentID
	}
	return ""
}

// openTodo opens the todo's worktree in the configured editor on the Dash machine.
func (s *Server) openTodo(w http.ResponseWriter, r *http.Request) {
	sv, t, ok := s.todo(w, r)
	if !ok {
		return
	}
	var err error
	if t.OnRunner() {
		// Its worktree is on its runner: the runner's editor opens it there.
		err = sv.onRunner(r.Context(), t, func(ctx context.Context) error { return s.Dispatch.Open(ctx, t) })
	} else if s.hub() {
		err = fmt.Errorf("%w, so it has no worktree to open", errNotRunYet)
	} else {
		err = s.openWorktree(t)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// openWorktree opens t's worktree in -editor, on this computer.
func (s *Server) openWorktree(t model.Todo) error {
	if s.Editor == "" {
		return fmt.Errorf("%w: no editor configured; start dash with -editor (e.g. -editor code)", errBadRequest)
	}
	if t.Worktree == nil || t.Worktree.Path == "" {
		return fmt.Errorf("%w: this task has no worktree", errBadRequest)
	}
	if err := localrun.Check("editor: " + s.Editor); err != nil {
		return err
	}
	args := append(strings.Fields(s.Editor), t.Worktree.Path)
	cmd := exec.Command(args[0], args[1:]...)
	localrun.Detach(cmd) // outlives the request
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func (s *Server) getTodo(w http.ResponseWriter, r *http.Request) {
	_, t, ok := s.todo(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) updateTodo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title       *string           `json:"title"`
		Prompt      *string           `json:"prompt"`
		Priority    mcptools.Priority `json:"priority"`    // a number or "high", "urgent"; null or "none" unsets it
		Attachments *[]string         `json:"attachments"` // upload ids; replaces the list
		DependsOn   *[]string         `json:"depends_on"`  // todo ids; replaces the list
		BuildsOn    *string           `json:"builds_on"`   // a todo id; "" builds on none
		Model       *string           `json:"model"`       // "" goes back to the default
		RunOn       *string           `json:"run_on"`      // a runner id; "" runs on any of the project's
		Prefers     *[]string         `json:"prefers"`     // runner labels it would rather run on; [] clears them
		PreferWait  *int              `json:"prefer_wait"` // minutes it waits for them; 0: the project's
		Tags        *[]string         `json:"tags"`        // replaces the tags; [] clears them
		ParentID    *string           `json:"parent_id"`   // a parent task; "" takes it out of its parent
	}
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	var atts *[]model.Attachment
	if req.Attachments != nil {
		a, err := sv.attachments(*req.Attachments)
		if err != nil {
			writeErr(w, err)
			return
		}
		atts = &a
	}
	t, err := sv.editTodo(r.PathValue("tid"), mcptools.TodoUpdate{
		Title: req.Title, Prompt: req.Prompt, DependsOn: req.DependsOn, BuildsOn: req.BuildsOn, Model: req.Model, RunOn: req.RunOn, Tags: req.Tags,
		ParentID: req.ParentID, Priority: req.Priority.Value, ClearPriority: req.Priority.Set && req.Priority.Value == nil,
		Prefers: req.Prefers, PreferWait: req.PreferWait,
	}, atts)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// deleteTodo deletes a task. A parent's children stand alone again, or
// with ?children=delete are deleted with it (see removeParent).
func (s *Server) deleteTodo(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	id := r.PathValue("tid")
	var err error
	if t, gerr := sv.data.GetTodo(id); gerr == nil && t.IsParent() {
		err = sv.removeParent(r.Context(), id, r.URL.Query().Get("children") == "delete")
	} else {
		err = sv.removeTodo(r.Context(), id)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// todoAction handles a POST /api/todos/{tid}/… that does one thing to the
// task (sv.enqueue, sv.startNow, sv.approve, sv.closeTodo) and answers the
// task with code.
func (s *Server) todoAction(do func(*service, string) (model.Todo, error), code int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sv, ok := s.service(w, r)
		if !ok {
			return
		}
		t, err := do(sv, r.PathValue("tid"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, code, t)
	}
}

func (s *Server) cancelTodo(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	t, accepted, err := sv.cancel(r.PathValue("tid"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if accepted { // worker will mark it failed("canceled")
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) pauseTodo(w http.ResponseWriter, r *http.Request) {
	sv, cur, ok := s.todo(w, r)
	if !ok {
		return
	}
	t, err := s.Todos.Pause(cur.ID)
	if errors.Is(err, queue.ErrOnRunner) {
		if err = sv.pauseOnRunner(r.Context(), cur); err == nil {
			t, err = sv.data.GetTodo(cur.ID)
		}
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) resumeTodo(w http.ResponseWriter, r *http.Request) {
	sv, cur, ok := s.todo(w, r)
	if !ok {
		return
	}
	if sv.c.User != 0 && cur.Paused && cur.RunBy != sv.c.User {
		// Resuming starts its run again: it is for them now (see
		// store.OrgStore.UpdateTodo), set before it can be sent.
		if _, err := sv.data.UpdateTodo(cur.ID, func(x *model.Todo) error { x.RunBy = sv.c.User; return nil }); err != nil {
			writeErr(w, err)
			return
		}
	}
	t, err := s.Todos.Resume(cur.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// pauseProject pauses a project: none of its tasks starts, and its queued
// and running ones, here or on runners, are paused. missed counts the
// running ones that couldn't be (a runner out of reach): they carry on.
func (s *Server) pauseProject(w http.ResponseWriter, r *http.Request) {
	sv, p, ok := s.project(w, r)
	if !ok {
		return
	}
	p, missed, err := s.Todos.PauseProject(p.ID, func(t model.Todo) error { return sv.pauseOnRunner(r.Context(), t) })
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": p, "missed": missed})
}

func (s *Server) resumeProject(w http.ResponseWriter, r *http.Request) {
	_, p, ok := s.project(w, r)
	if !ok {
		return
	}
	p, err := s.Todos.ResumeProject(p.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) todoDiff(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	id := r.PathValue("tid")
	diff, err := sv.diff(r.Context(), id)
	if err != nil {
		writeErr(w, err)
		return
	}
	// Viewed marks this diff outdates clear now (viewed.go).
	if t, err := sv.data.GetTodo(id); err == nil && reviewed(t) {
		_, _ = sv.setReviewFiles(id, diff)
	}
	writeText(w, diff)
}

// todoChanges returns the patch a todo's worktree has made (t.Worktree must be set).
func (s *Server) todoChanges(ctx context.Context, p model.Project, t model.Todo) (string, error) {
	if t.Status == model.StatusMerged {
		// The branch is gone after merging; show the commit that landed it.
		if t.MergedCommit == "" {
			return "", nil
		}
		diff, err := s.Git.Show(ctx, p.ID, p.Path, t.MergedCommit)
		if err != nil {
			return "", nil // e.g. a PR merged on GitHub that this checkout hasn't fetched
		}
		return diff, nil
	}
	return s.Git.Diff(ctx, p.ID, p.Path, p.For(t).Base(), t.Worktree.Branch)
}

// todoLog is the todo's log (GET /api/todos/{tid}/log, and on a runner the
// hub's GET /api/hub/tasks/{htid}/log for a task it sent here).
func (s *Server) todoLog(lookup taskLookup) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sv, t, ok := lookup(w, r)
		if !ok {
			return
		}
		log, err := sv.log(t.ID)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeText(w, log)
	}
}

// todoEvents is the todo's worker events, oldest first, for its timeline
// (GET /api/todos/{tid}/events, and on a runner the hub's GET
// /api/hub/tasks/{htid}/events for a task it sent here).
func (s *Server) todoEvents(lookup taskLookup) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sv, t, ok := lookup(w, r)
		if !ok {
			return
		}
		if t.OnRunner() {
			b, err := sv.fetchFromRunner(r.Context(), t, "events")
			if err != nil {
				writeErr(w, err)
				return
			}
			if merged, ok := s.withHubNotes(t.ID, b); ok {
				writeJSON(w, http.StatusOK, merged)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(b)
			return
		}
		evs, err := s.Todos.Log.Events(t.ID)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, evs)
	}
}

// reworkTodo sends a reviewed (or failed) todo back to the queue with
// feedback; the next run reuses its worktree so Claude builds on its changes.
func (s *Server) reworkTodo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Feedback    string   `json:"feedback"`
		Attachments []string `json:"attachments"` // upload ids, e.g. a screenshot of what's wrong
		// Comments sends the task's draft comments on its diff too, before feedback.
		Comments bool `json:"comments"`
	}
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	atts, err := sv.attachments(req.Attachments)
	if err != nil {
		writeErr(w, err)
		return
	}
	t, err := sv.reworkWith(r.PathValue("tid"), req.Feedback, atts, req.Comments)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// taskLookup finds the task a request is about and its service: s.todo for
// a task of this Dash, s.hubTaskFor for a hub's task run here. When it can't,
// it has answered and returns false.
type taskLookup func(http.ResponseWriter, *http.Request) (*service, model.Todo, bool)

// mergePRTodo merges a task's pull request on GitHub (POST
// /api/todos/{tid}/merge-pr, and the hub's POST
// /api/hub/tasks/{htid}/merge-pr), body {"method": "squash"|"merge"|"rebase"}
// or none for the project's method: see service.mergePR. For a hub's task
// the hub checked who may merge; the merge runs with this runner's gh, in its
// clone.
func (s *Server) mergePRTodo(lookup taskLookup) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sv, t, ok := lookup(w, r)
		if !ok {
			return
		}
		var req dispatch.MergePR
		if err := decodeOptional(r, &req); err != nil {
			writeErr(w, err)
			return
		}
		res, err := sv.mergePR(r.Context(), t, req.Method)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	}
}

// revertTodo undoes a merged todo on its project's merge worker (POST
// /api/todos/{tid}/revert, and the hub's POST /api/hub/tasks/{htid}/revert);
// the todo updates when it's done (or an "Undo:" todo appears if Claude has
// to do it by hand).
func (s *Server) revertTodo(lookup taskLookup) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sv, t, ok := lookup(w, r)
		if !ok {
			return
		}
		if err := sv.revert(r.Context(), t); err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}
}

// errNotRunYet is why the hub can't do something to a task's work: it has
// none before a runner has run it (the hub keeps no worktrees).
var errNotRunYet = fmt.Errorf("%w: this task hasn't run on a runner yet", errBadRequest)

// errHubHasNoProjects is why the hub refuses a project on its own disk.
var errHubHasNoProjects = fmt.Errorf("%w: the hub keeps no projects on its own computer. Create a local-only project on a runner of yours "+
	"(POST /api/runners/{id}/projects; in the app, pick it beside Add project's title), add repositories already on it (POST /api/runners/{id}/repos), "+
	"or share a repository by giving its remote_url (or github OWNER/REPO) and the runner labels it runs on (runs_on)", errBadRequest)

// hubHasNoProjects is errHubHasNoProjects, telling a member without a
// runner first that they need one.
func (sv *service) hubHasNoProjects() error {
	if !sv.s.hasOwnRunner(sv.c) {
		return fmt.Errorf("%w. %s", errHubHasNoProjects, youHaveNoRunner)
	}
	return errHubHasNoProjects
}

func (s *Server) cleanupProject(w http.ResponseWriter, r *http.Request) {
	_, _, ok := s.project(w, r)
	if !ok {
		return
	}
	rep, err := s.Merges.Cleanup(r.Context(), r.PathValue("pid"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"report": rep, "summary": rep.String()})
}

func (s *Server) getCI(w http.ResponseWriter, r *http.Request) {
	_, _, ok := s.project(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.ciStatus(r.PathValue("pid"), s.CI.Status(r.PathValue("pid"))))
}

// ciStatusJSON is a project's CI status as its endpoints send it: with the
// successful runs of its past release builds, which the pipeline's Build
// progress bars measure release-only workflows by (ci.ReleaseHistory).
// ci.updated events leave them out; the browser keeps the ones it has.
type ciStatusJSON struct {
	ci.Status
	ReleaseHistory []ci.HistoryRun `json:"release_history"`
}

func (s *Server) ciStatus(pid string, st ci.Status) ciStatusJSON {
	return ciStatusJSON{Status: st, ReleaseHistory: s.CI.ReleaseHistory(pid)}
}

func (s *Server) refreshCI(w http.ResponseWriter, r *http.Request) {
	_, _, ok := s.project(w, r)
	if !ok {
		return
	}
	st, err := s.CI.Refresh(r.Context(), r.PathValue("pid"))
	if err != nil && st.ProjectID == "" {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.ciStatus(r.PathValue("pid"), st)) // a gh failure is reported in st.Error
}

// releaseBuilds handles GET /api/projects/{pid}/ci/releases: the builds of
// the project's latest release tags, the most recently pushed first (?limit=,
// default 50), or of one tag (?tag=; 404 when Dash knows nothing of it).
func (s *Server) releaseBuilds(w http.ResponseWriter, r *http.Request) {
	_, p, ok := s.project(w, r)
	if !ok {
		return
	}
	if tag := r.URL.Query().Get("tag"); tag != "" {
		b, err := s.CI.ReleaseBuild(p.ID, tag)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, b)
		return
	}
	limit := 50
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 {
		limit = min(n, store.KeepReleaseBuilds)
	}
	bs, err := s.CI.ReleaseBuilds(p.ID, limit)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, bs)
}

// retryCI re-runs the default branch's newest build on GitHub Actions.
func (s *Server) retryCI(w http.ResponseWriter, r *http.Request) {
	_, _, ok := s.project(w, r)
	if !ok {
		return
	}
	st, err := s.CI.Retry(r.Context(), r.PathValue("pid"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, err)
			return
		}
		writeErr(w, fmt.Errorf("%w: %v", errBadRequest, err))
		return
	}
	writeJSON(w, http.StatusOK, s.ciStatus(r.PathValue("pid"), st))
}

// investigateCI asks Claude to look into the failing build now.
func (s *Server) investigateCI(w http.ResponseWriter, r *http.Request) {
	sv, _, ok := s.project(w, r)
	if !ok {
		return
	}
	t, err := s.CI.Investigate(r.Context(), r.PathValue("pid"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, err)
			return
		}
		writeErr(w, fmt.Errorf("%w: %v", errBadRequest, err))
		return
	}
	if t.ID != "" && sv.c.User != 0 {
		// Asked for by them: theirs, so it runs on their runners (until
		// then it waits for a shared one, as Dash's own work).
		if nt, err := sv.data.UpdateTodo(t.ID, func(x *model.Todo) error { x.RunBy = sv.c.User; return nil }); err == nil {
			t = nt
			s.Todos.Kick()
		}
	}
	writeJSON(w, http.StatusCreated, t)
}

// ---------------------------------------------------------------- processes

func (s *Server) listProcesses(w http.ResponseWriter, r *http.Request) {
	_, _, ok := s.project(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, nonNil(s.Procs.List(r.PathValue("pid"))))
}

// errDeployProcess refuses to start the deploy preset as a process, here
// or on a runner: a deploy is a deploy record now (deploys.go), to one of
// the environments.
var errDeployProcess = fmt.Errorf("%w: deploy to an environment from the Deploys page (POST /api/projects/{id}/deploys)", errBadRequest)

// startProcess launches a web server, a one-off task, or a PTY. With todo_id
// it runs inside that todo's worktree, so changes can be tried before merging.
func (s *Server) startProcess(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind    model.ProcessKind `json:"kind"`    // web | task | pty
		Preset  string            `json:"preset"`  // run | test | deploy — uses the project's command
		Command string            `json:"command"` // overrides preset
		TodoID  string            `json:"todo_id"`
		Cols    uint16            `json:"cols"`
		Rows    uint16            `json:"rows"`
	}
	sv, p, ok := s.project(w, r)
	if !ok {
		return
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	dir := p.Path
	if req.TodoID != "" {
		t, err := sv.data.GetTodo(req.TodoID)
		if err != nil {
			writeErr(w, err)
			return
		}
		if t.Worktree == nil || t.ProjectID != p.ID {
			writeErr(w, fmt.Errorf("%w: task has no worktree in this project", errBadRequest))
			return
		}
		dir = t.Worktree.Path
	}
	// The dashboard finds its quick actions and its shell by these (see
	// model.Process): a hub lists this computer's processes with its own
	// project path, which isn't this clone's.
	o := runner.Origin{Main: req.TodoID == ""}
	if req.Command == "" {
		if req.Preset == model.CmdDeploy {
			writeErr(w, errDeployProcess)
			return
		}
		if why := p.Held(req.Preset); why != "" {
			writeError(w, http.StatusForbidden, why)
			return
		}
		req.Command = map[string]string{"run": p.RunCommand, "test": p.TestCommand}[req.Preset]
		if req.Command != "" {
			o.Preset = req.Preset
		}
	}
	// From the hub for another member than this runner's owner: only on a
	// shared runner, with its API key alone (hubshared.go). Terminals and
	// commands the hub names are the owner's alone (hubCheck).
	if shared, err := s.requestShared(r, "runs a project command"); forbid(w, err) {
		return
	} else if shared {
		o.Env = s.sharedEnv()
	}
	if req.Command == "" && req.Kind != model.ProcPTY {
		writeErr(w, fmt.Errorf("%w: no command given and project has no %q command configured", errBadRequest, req.Preset))
		return
	}

	warning := ""
	if dir == p.Path && req.Kind != model.ProcPTY {
		var err error
		if warning, err = s.checkoutWarning(r.Context(), p, req.Preset == "deploy"); err != nil {
			writeErr(w, err)
			return
		}
	}

	var (
		proc model.Process
		err  error
	)
	switch req.Kind {
	case model.ProcWeb:
		proc, err = s.Procs.StartWeb(p.ID, dir, req.Command, o)
	case model.ProcTask, "":
		proc, err = s.Procs.StartTask(p.ID, dir, req.Command, o)
	case model.ProcPTY:
		proc, err = s.Procs.StartPTY(p.ID, dir, req.Command, req.Cols, req.Rows, o)
	default:
		err = fmt.Errorf("%w: unknown kind %q", errBadRequest, req.Kind)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		model.Process
		Warning string `json:"warning,omitempty"`
	}{proc, warning})
}

// checkoutWarning looks at the folder of a project that guards its
// checkout (a runner's checkout of its hub's project, maybe an adopted one
// its owner also works in) before a command runs there: with uncommitted
// changes to tracked files, a deploy is refused (it would ship work nobody
// committed) and anything else runs with the returned warning.
func (s *Server) checkoutWarning(ctx context.Context, p model.Project, refuse bool) (string, error) {
	if !p.GuardsCheckout() {
		return "", nil
	}
	files, err := s.Git.CheckoutChanges(ctx, p.ID, p.Path)
	if err != nil || len(files) == 0 {
		return "", nil
	}
	what := strings.Join(files, ", ")
	if len(files) > 5 {
		what = strings.Join(files[:5], ", ") + fmt.Sprintf(" and %d more", len(files)-5)
	}
	if refuse {
		return "", fmt.Errorf("%w: %s has uncommitted changes (%s); commit or stash them before deploying from it", errBadRequest, p.Path, what)
	}
	return fmt.Sprintf("%s has uncommitted changes (%s): this runs with them, and tasks wait to land until they're committed or stashed", p.Path, what), nil
}

func (s *Server) stopProcess(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	if _, err := sv.process(r.PathValue("procid")); err != nil {
		writeErr(w, err)
		return
	}
	if err := s.Procs.Stop(r.PathValue("procid")); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// ---------------------------------------------------------------- permissions & usage

// listPermissions is the permission prompts waiting in the caller's org.
func (s *Server) listPermissions(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.pendingPerms(sv, r.URL.Query().Get("project")))
}

// pendingPerms are the permission requests and questions waiting in the
// caller's projects (project's only, unless ""), oldest first.
func (s *Server) pendingPerms(sv *service, project string) []perm.Request {
	all := s.Perms.Pending(project)
	if s.Dispatch != nil {
		// The hub's tasks wait on their runners' requests.
		all = append(all, s.Dispatch.Permissions(project)...)
		slices.SortStableFunc(all, func(a, b perm.Request) int { return a.Created.Compare(b.Created) })
	}
	out := []perm.Request{}
	for _, req := range all {
		if sv.data.OwnsProject(req.ProjectID) {
			out = append(out, req)
		}
	}
	return out
}

func (s *Server) decidePermission(w http.ResponseWriter, r *http.Request) {
	var req dispatch.PermissionAnswer // Decision: allow | always | deny
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	id := r.PathValue("id")
	if !s.pendingHere(id) && s.Dispatch != nil {
		// A request of a hub's task, waiting on its runner.
		pr, ok := s.Dispatch.Permission(id)
		if !ok || !sv.data.OwnsProject(pr.ProjectID) {
			writeErr(w, store.ErrNotFound)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		if err := s.DecideOnRunner(ctx, id, sv.c.User, req); err != nil {
			if errors.Is(err, perm.ErrNotFound) {
				err = store.ErrNotFound
			}
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.decideHere(w, id, req, func(pr perm.Request) bool { return sv.data.OwnsProject(pr.ProjectID) })
}

// DecideOnRunner answers a, from user by (0: someone unknown, such as the
// bearer of a notification's action), to the permission request id of a
// hub's task, waiting on its runner. It is perm.ErrNotFound when no runner
// waits on id.
func (s *Server) DecideOnRunner(ctx context.Context, id string, by int64, a dispatch.PermissionAnswer) error {
	pr, rn, ok := s.Dispatch.PermissionRunner(id)
	if !ok {
		return perm.ErrNotFound
	}
	err := s.Dispatch.DecidePermission(ctx, id, s.extGrantBy(pr, rn, by), a.Decision, a.Message, a.Answers)
	if errors.Is(err, dispatch.ErrExtNotYours) {
		err = fmt.Errorf("%w: %v", errForbidden, err)
	}
	return err
}

// extGrantBy is how far user by may allow request pr, of a task on runner
// rn, to use a tool of the task's user's remote MCP servers. On the task's
// user's own runner, the hub doesn't check the run's tool calls
// (runnerExtUser). On someone else's, the runner's owner makes up the
// requests the runner shows, so only the task's user may allow them, and
// only for the task.
func (s *Server) extGrantBy(pr perm.Request, rn tunnel.Runner, by int64) dispatch.ExtGrant {
	if !dispatch.ExtTool(pr.Tool) {
		return dispatch.ExtForProject
	}
	t, err := s.Store.ForOrg(pr.OrgID).GetTodo(pr.TodoID)
	if err != nil {
		return dispatch.ExtRefused
	}
	owner, err := s.TaskOwner(t)
	switch {
	case err != nil:
		return dispatch.ExtRefused
	case owner.User == rn.OwnerID():
		return dispatch.ExtForProject
	case by != 0 && by == owner.User:
		return dispatch.ExtForTask
	}
	return dispatch.ExtRefused
}

// pendingHere reports whether permission request id waits on this Dash.
func (s *Server) pendingHere(id string) bool {
	if s.Perms == nil {
		return false
	}
	_, ok := s.Perms.Get(id)
	return ok
}

// decideHere answers permission request id, waiting on this Dash, with a,
// when mayAnswer says the caller may answer it.
func (s *Server) decideHere(w http.ResponseWriter, id string, a dispatch.PermissionAnswer, mayAnswer func(perm.Request) bool) {
	gone := fmt.Errorf("%w: that permission request was answered or has ended", store.ErrNotFound)
	if s.Perms == nil {
		writeErr(w, gone)
		return
	}
	if pr, ok := s.Perms.Get(id); !ok || !mayAnswer(pr) {
		writeErr(w, gone)
		return
	}
	if err := s.Perms.DecideAnswers(id, a.Decision, a.Message, a.Answers); err != nil {
		if errors.Is(err, perm.ErrNotFound) {
			writeErr(w, gone)
			return
		}
		writeErr(w, fmt.Errorf("%w: %v", errBadRequest, err))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getUsage(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.usageFor(r))
}

// usageFor is the usage the dashboard shows r's caller. The hub doesn't run
// Claude, so it has no usage of its own: it shows the caller's, as their
// runner last reported it, and how the hub paces the caller's Claude
// account. With runners on several Claude accounts it lists each account's
// usage and pace in Accounts too (see usageView).
func (s *Server) usageFor(r *http.Request) usageView {
	var snap usage.Snapshot
	if s.Usage != nil {
		snap = s.Usage.Snapshot()
	}
	if !s.hub() {
		return usageView{Snapshot: snap}
	}
	c, err := s.caller(r)
	if err != nil {
		return usageView{Snapshot: snap}
	}
	now := time.Now()
	manual, reason := snap.ManualPause, snap.Reason
	v := usageView{Snapshot: s.accountSnapshot(c, s.callerAccount(c), s.runnerUsage(c), manual, reason, now),
		Accounts: s.callerAccounts(c, manual, reason, now)}
	var ws []waits
	for _, a := range v.Accounts {
		ws = append(ws, waits{active: a.Active, snap: a.Snapshot})
	}
	combinePause(&v.Snapshot, ws)
	return v
}

// callerAccount is the Claude account c's runners are logged in to (the
// one an online runner reported last), or "".
func (s *Server) callerAccount(c Caller) string {
	var best *tunnel.Runner
	for _, r := range s.claudeRunners(c) {
		if r.Account() == "" {
			continue
		}
		if best == nil || (r.Online && !best.Online) || (r.Online == best.Online && r.Reported.At.After(best.Reported.At)) {
			best = &r
		}
	}
	if best == nil {
		return ""
	}
	return best.Account()
}

// accountRunners are the names of the runners in c's org logged in to
// account (the hub paces them together, with any of other orgs').
func (s *Server) accountRunners(c Caller, account string) []string {
	var out []string
	for _, r := range s.fleet().List() {
		if r.OrgID() == c.Org && r.Account() == account {
			out = append(out, r.Name)
		}
	}
	return out
}

// canPaceAccount reports whether c may change how the hub paces the
// runners on account: whoever may manage one of them in c's org (its
// owner, an org admin).
func (s *Server) canPaceAccount(c Caller, account string) bool {
	fl := s.fleet()
	if fl == nil || account == "" {
		return false
	}
	for _, r := range fl.List() {
		if r.Account() == account && s.canManageRunner(c, r) {
			return true
		}
	}
	return false
}

// runnerUsage is c's Claude usage as one of c's runners last reported it:
// an online runner's before an offline one's, the newest report first.
func (s *Server) runnerUsage(c Caller) *usage.Snapshot {
	var best *tunnel.Runner
	for _, r := range s.claudeRunners(c) {
		if r.Reported == nil || r.Reported.Usage == nil || !r.Reported.Usage.Known {
			continue
		}
		if best == nil || (r.Online && !best.Online) ||
			(r.Online == best.Online && r.Reported.At.After(best.Reported.At)) {
			best = &r
		}
	}
	if best == nil {
		return nil
	}
	return best.Reported.Usage
}

// pauseQueue pauses or resumes the task queue, which every org shares:
// only platform admins may.
func (s *Server) pauseQueue(paused bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.adminOnly(w, r) {
			return
		}
		s.Usage.SetManualPause(paused)
		if !paused {
			s.Todos.Kick()
		}
		writeJSON(w, http.StatusOK, s.Usage.Snapshot())
	}
}

// putQueuePace changes the "Follow weekly pace" settings. On the hub they
// are a Claude account's (see dispatch.Pacer): the caller's own, or the one
// they name, which the owner of a runner on it or an org admin may change.
// Elsewhere they are this Dash's own, for platform admins.
func (s *Server) putQueuePace(w http.ResponseWriter, r *http.Request) {
	if s.hub() {
		s.putAccountPace(w, r)
		return
	}
	if !s.adminOnly(w, r) {
		return
	}
	var req usage.PaceSettings
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if s.Usage == nil {
		writeError(w, http.StatusServiceUnavailable, "this Dash doesn't track Claude usage")
		return
	}
	if s.Usage.Snapshot().Pace.Hub {
		writeError(w, http.StatusConflict, "the hub paces this runner, with the others on its Claude account: change it in the hub's dashboard")
		return
	}
	if req.MaxParallel < 0 || req.MaxParallel > usage.MaxPaceParallel {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("max_parallel must be between 0 and %d", usage.MaxPaceParallel))
		return
	}
	if err := s.Usage.SetPace(req); err != nil {
		writeError(w, http.StatusInternalServerError, "save the pace settings: "+err.Error())
		return
	}
	s.Todos.Kick()
	writeJSON(w, http.StatusOK, s.Usage.Snapshot())
}

var errNoAccount = errors.New("none of your runners has said which Claude account it is logged in to yet: update Dash on it, and make sure claude is logged in there")

func (s *Server) putAccountPace(w http.ResponseWriter, r *http.Request) {
	c, ok := s.callerOr(w, r)
	if !ok {
		return
	}
	var req usage.PaceSettings
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	acct := strings.ToLower(strings.TrimSpace(req.Account))
	if acct == "" {
		acct = s.callerAccount(c)
	}
	if acct == "" {
		writeError(w, http.StatusBadRequest, errNoAccount.Error())
		return
	}
	if !s.canPaceAccount(c, acct) {
		writeError(w, http.StatusForbidden, "only the owner of a runner logged in to that Claude account, or an admin of the organization, can change its pace")
		return
	}
	if !dispatch.ValidBoost(req.MaxBoost) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("max_boost must be between 1 and %g", usage.MaxBoostCap))
		return
	}
	if s.Dispatch == nil || s.Dispatch.Pacer == nil {
		writeError(w, http.StatusServiceUnavailable, "this hub doesn't pace its runners")
		return
	}
	if err := s.Dispatch.Pacer.Set(acct, usage.PaceSettings{Follow: req.Follow, MaxBoost: req.MaxBoost}); err != nil {
		writeError(w, http.StatusInternalServerError, "save the pace settings: "+err.Error())
		return
	}
	s.Todos.Kick()
	writeJSON(w, http.StatusOK, s.usageFor(r))
}

// ---------------------------------------------------------------- utils

func cleanList(xs []string) []string {
	var out []string
	for _, x := range xs {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

func set[T any](dst *T, src *T) {
	if src != nil {
		*dst = *src
	}
}

// setClamped sets *dst to *src kept between 0 and hi (no upper bound when
// hi <= 0), when src is set.
func setClamped(dst *int, src *int, hi int) {
	if src == nil {
		return
	}
	v := max(0, *src)
	if hi > 0 {
		v = min(v, hi)
	}
	*dst = v
}

// setPtr sets *dst to a copy of *src, when src is set, so dst doesn't share
// src's value.
func setPtr[T any](dst **T, src *T) {
	if src != nil {
		v := *src
		*dst = &v
	}
}

func nonNil[T any](xs []T) []T {
	if xs == nil {
		return []T{}
	}
	return xs
}

// checkCloneURL checks a project's clone_url: "" (none), or a remote a
// runner clones (gitops.CheckRemote) that carries no password or token,
// which would be stored with the project and shown to everyone in it.
func checkCloneURL(u string) (string, error) {
	u = strings.TrimSpace(u)
	if u == "" {
		return "", nil
	}
	if err := gitops.CheckRemote(u); err != nil {
		return "", fmt.Errorf("%w: %w", errBadRequest, err)
	}
	if x, err := url.Parse(u); err == nil && x.User != nil {
		if _, ok := x.User.Password(); ok || (x.Scheme == "https" && x.User.Username() != "") {
			return "", fmt.Errorf("%w: clone_url must not hold credentials: set them up on the runner (an SSH key, or a git credential helper)", errBadRequest)
		}
	}
	return u, nil
}
