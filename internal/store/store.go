// Package store keeps Dash state in memory and persists it to SQLite.
//
// Reads are served from the in-memory copy under an RWMutex; every mutation
// changes memory and writes the rows it touched in one transaction while
// holding the write lock. If the write fails, memory is reloaded from the
// database so the two never disagree.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/klahr/dash/internal/metrics"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/randid"
)

var ErrNotFound = errors.New("not found")

// ErrReviewing is returned when a todo Claude is reviewing would change status.
var ErrReviewing = errors.New("task is being reviewed; wait until the review finishes")

// ErrBadDependency is returned when a todo's DependsOn names itself, a todo
// that doesn't exist or is in another project, or would make a cycle.
var ErrBadDependency = errors.New("invalid dependency")

// CleanPath expands a leading ~ and makes path absolute, so a project path
// typed as "~/src/app" doesn't resolve against the server's working directory.
func CleanPath(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			path = filepath.Join(home, path[1:])
		}
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

// Publisher receives an event after every successful mutation.
type Publisher interface{ Publish(model.Event) }

type snapshot struct {
	Projects map[string]*model.Project `json:"projects"`
	Todos    map[string]*model.Todo    `json:"todos"`
	// Chat is the general chat of a state.json from before users; it is
	// imported as the first user's (see Accounts.Bootstrap).
	Chat []model.ChatMessage `json:"chat,omitempty"`
	// MainChats are the general chats, one per user and org, keyed by
	// mainChatOwner.
	MainChats map[string][]model.ChatMessage `json:"-"`
	// TodoChats are conversations about one todo, keyed by todo id. Kept
	// apart from Todo so they aren't broadcast with every todo update.
	TodoChats map[string][]model.ChatMessage `json:"todo_chats,omitempty"`
	// ProjectChats are each user's own conversations about one project,
	// keyed by projectChatOwner. A state.json's shared project chats
	// (project_chats) aren't imported.
	ProjectChats map[string][]model.ChatMessage `json:"-"`
	// Issues are a state.json's issues, from before issues became draft
	// tasks: importLegacy turns them into tasks (see issuesToTasks).
	Issues map[string]*legacyIssue `json:"issues,omitempty"`
	// ScanRuns are the recent runs of each project's scans, keyed by run id.
	ScanRuns map[string]*model.ScanRun `json:"scan_runs,omitempty"`
	// ScanSettings are the schedule changes and approvals users made, keyed by
	// "<project id>/<scan name>".
	ScanSettings map[string]*model.ScanSetting `json:"scan_settings,omitempty"`
	// ScanTemplates are the custom scans users wrote in Dash, keyed by
	// "<project id>/<scan name>".
	ScanTemplates map[string]*model.ScanTemplate `json:"scan_templates,omitempty"`
	// Goals are the projects' goals, keyed by goal id, and GoalChats their
	// coordinators' conversations.
	Goals     map[string]*model.Goal         `json:"-"`
	GoalChats map[string][]model.ChatMessage `json:"-"`
	// Deploys are the projects' deploys, keyed by id, without their logs.
	Deploys map[string]*model.Deploy `json:"-"`
}

type Store struct {
	mu   sync.RWMutex
	db   *sql.DB
	pub  Publisher
	data snapshot
	// orgs mirrors each project's org (project id → int64) outside mu, so
	// the event hub can look it up while a mutation holding mu publishes.
	orgs sync.Map
	// Now, if set, is the clock of scan settings' UpdatedAt, which scan
	// schedules count from (tests); default time.Now.
	Now func() time.Time
	// SlugReserved, if set, reports whether a slug is reserved for org
	// subdomains (default: DefaultReservedSlugs). Set it before serving.
	SlugReserved func(slug string) bool
	// sealer seals the secrets kept in the database (secrets.go); nil
	// without a key. Set before serving (SetSealer).
	sealer SecretSealer
	// lastTodoAt is the newest CreatedAt createTodo gave (under mu): the
	// next is after it, so tasks made in a row sort in the order made even
	// where the clock reads the same twice (Windows).
	lastTodoAt time.Time

	// planLinks indexes the planning cards' links by what they link to
	// (linkKey), so a change to a linked task or goal is announced to
	// Planning (see emitTo). Its own lock: emitTo runs under mu.
	planMu    sync.Mutex
	planLinks map[string][]planRef

	// runOnCheck checks a task's runner against its owners (SetRunOnCheck);
	// nil: no check (not a hub).
	runOnCheck RunOnCheck
}

// NewID returns a short random ID.
func NewID() string { return randid.ID() }

// Open opens (or creates) the SQLite database at path and loads it. On
// first start, a state.json beside it is imported once. Todos that were in
// progress when Dash stopped are put back in the queue; their worktrees are
// reused.
func Open(path string, pub Publisher) (*Store, error) {
	if err := copyTemplate(path); err != nil { // tests only (UseMigratedTemplateInTests)
		return nil, err
	}
	return openPath(path, pub)
}

// openPath is Open without the tests' migrated template: a new database is
// migrated from scratch.
func openPath(path string, pub Publisher) (*Store, error) {
	db, err := openDB(path)
	if err != nil {
		return nil, err
	}
	s, err := open(db, path, pub)
	if err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func open(db *sql.DB, path string, pub Publisher) (*Store, error) {
	if err := migrate(db, func(from, to int) error {
		dest := PreMigrationBackup(path, from, to, time.Now())
		if err := Backup(context.Background(), path, dest); err != nil {
			return err
		}
		slog.Info("database backed up before migrating", "from", from, "to", to, "backup", dest)
		return nil
	}); err != nil {
		return nil, err
	}
	if err := migrateIssues(db); err != nil {
		return nil, fmt.Errorf("turn issues into tasks: %w", err)
	}
	if legacy := filepath.Join(filepath.Dir(path), LegacyFile); legacy != filepath.Clean(path) {
		if err := importLegacy(db, legacy); err != nil {
			return nil, err
		}
	}
	s := &Store{db: db, pub: pub}
	if err := s.reloadLocked(); err != nil {
		return nil, err
	}
	var projects []*model.Project
	for _, p := range s.data.Projects {
		moved := p.MigrateDeploy() // a state.json's: the SQL migration ran before it was imported
		if clean := CleanPath(p.Path); clean != p.Path || moved {
			p.Path = clean
			projects = append(projects, p)
		}
	}
	var todos []*model.Todo
	for _, t := range s.data.Todos {
		// A todo running on a runner keeps running there; the runner
		// reports on it again when it reconnects.
		if (t.Status == model.StatusInProgress && t.Runner == "") || t.Reviewing {
			if t.Status == model.StatusInProgress && t.Runner == "" {
				t.Status, t.Checking = model.StatusQueued, false
			}
			t.Reviewing = false // the chat turn died with the old process
			todos = append(todos, t)
		}
		// Merging todos stay merging: their jobs are lost with the old
		// process, but MergeQueue.Resume queues them again.
	}
	var goals []*model.Goal
	for _, g := range s.data.Goals {
		if g.Running { // its coordinator's turn died with the old process
			g.Running = false
			goals = append(goals, g)
		}
	}
	var runs []*model.ScanRun
	for _, r := range s.data.ScanRuns {
		if r.Status == model.ScanRunning { // the agent died with the old process (a crash or kill -9)
			now := time.Now()
			r.Status, r.FinishedAt, r.Activity = model.ScanInterrupted, &now, ""
			r.Note = "Dash stopped during the scan"
			runs = append(runs, r)
		}
	}
	err := inTx(db, func(tx *sql.Tx) error {
		for _, p := range projects {
			if err := putProject(tx, p); err != nil {
				return err
			}
		}
		for _, t := range todos {
			if err := putTodo(tx, t); err != nil {
				return err
			}
		}
		for _, r := range runs {
			if err := putScanRun(tx, r); err != nil {
				return err
			}
		}
		for _, g := range goals {
			if err := putGoal(tx, g); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

// Close closes the database. The store must not be used afterwards.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.db.Close()
}

// writeLocked persists a mutation the caller has made in memory: fn writes
// the rows it changed in one transaction. If that fails, memory is reloaded
// from the database, undoing the mutation, and the error is returned.
func (s *Store) writeLocked(fn func(*sql.Tx) error) error {
	err := inTx(s.db, fn)
	if err == nil {
		return nil
	}
	if lerr := s.reloadLocked(); lerr != nil {
		slog.Error("reload after a failed write", "err", lerr)
	}
	return err
}

// emit announces a change to projectID's records, as an event of the
// project's org. The caller holds the lock.
func (s *Store) emit(t model.EventType, projectID, todoID string, data any) {
	var org int64
	if p, ok := s.data.Projects[projectID]; ok {
		org = p.OrgID
	}
	s.emitTo(org, t, projectID, todoID, data)
}

func (s *Store) emitTo(org int64, t model.EventType, projectID, todoID string, data any) {
	if org == 0 {
		org = -1 // a project without an org (no accounts yet): only for subscribers of every org
	}
	if s.pub != nil {
		s.pub.Publish(model.Event{Type: t, ProjectID: projectID, TodoID: todoID, Data: data, Time: time.Now(), OrgID: org})
		s.emitLinked(t, todoID, data)
	}
}

// reload replaces memory with what the database holds, after the account
// code has changed rows beneath the store (Accounts.Bootstrap).
func (s *Store) reload() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reloadLocked()
}

// reloadLocked replaces memory, and the indexes built from it, with what
// the database holds. The caller holds the lock. If the load fails, memory
// is left as it was.
func (s *Store) reloadLocked() error {
	data, err := load(s.db)
	if err != nil {
		return err
	}
	s.data = data
	s.indexOrgsLocked()
	return s.loadPlanLinks()
}

// indexOrgsLocked rebuilds s.orgs from memory.
func (s *Store) indexOrgsLocked() {
	s.orgs.Clear()
	for id, p := range s.data.Projects {
		s.orgs.Store(id, p.OrgID)
	}
}

// defaultOrgLocked is the org a project created without one goes in, or 0
// before there are any orgs.
func (s *Store) defaultOrgLocked() int64 {
	var org sql.NullInt64
	_ = s.db.QueryRow("SELECT default_org_id FROM instance WHERE id = 1").Scan(&org)
	return org.Int64
}

// ProjectOrg is the org a project belongs to. It doesn't take the store's
// lock, so it may be called while publishing an event.
func (s *Store) ProjectOrg(projectID string) (int64, bool) {
	v, ok := s.orgs.Load(projectID)
	if !ok {
		return 0, false
	}
	return v.(int64), true
}

// TodoOrg is the org a todo belongs to: its project's.
func (s *Store) TodoOrg(todoID string) (int64, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.data.Todos[todoID]
	if !ok {
		return 0, false
	}
	p, ok := s.data.Projects[t.ProjectID]
	if !ok {
		return 0, false
	}
	return p.OrgID, true
}

// ---- Projects ----

func (s *Store) CreateProject(p model.Project) (model.Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p.ID == "" {
		p.ID = NewID()
	}
	p.CreatedAt = time.Now()
	if p.OrgID == 0 {
		p.OrgID = s.defaultOrgLocked()
	}
	s.data.Projects[p.ID] = &p
	if err := s.writeLocked(func(tx *sql.Tx) error { return putProject(tx, &p) }); err != nil {
		return p, err
	}
	s.orgs.Store(p.ID, p.OrgID)
	s.emit(model.EvProjectUpdated, p.ID, "", p)
	return p, nil
}

func (s *Store) GetProject(id string) (model.Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.data.Projects[id]
	if !ok {
		return model.Project{}, ErrNotFound
	}
	return *p, nil
}

func (s *Store) ListProjects() []model.Project {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.Project, 0, len(s.data.Projects))
	for _, p := range s.data.Projects {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *Store) UpdateProject(id string, fn func(*model.Project) error) (model.Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.data.Projects[id]
	if !ok {
		return model.Project{}, ErrNotFound
	}
	cp := *p
	if err := fn(&cp); err != nil {
		return *p, err
	}
	cp.ID, cp.OrgID = id, p.OrgID // a project never changes org
	s.data.Projects[id] = &cp
	if err := s.writeLocked(func(tx *sql.Tx) error { return putProject(tx, &cp) }); err != nil {
		return cp, err
	}
	s.emit(model.EvProjectUpdated, id, "", cp)
	return cp, nil
}

// DeleteProject forgets a project with its todos and chats, and returns the
// todos it removed. Files on disk are the caller's business.
func (s *Store) DeleteProject(id string) ([]model.Todo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	proj, ok := s.data.Projects[id]
	if !ok {
		return nil, ErrNotFound
	}
	org := proj.OrgID
	var todos []model.Todo
	for tid, t := range s.data.Todos {
		if t.ProjectID == id {
			todos = append(todos, *t)
			delete(s.data.Todos, tid)
			delete(s.data.TodoChats, tid)
		}
	}
	for rid, r := range s.data.ScanRuns {
		if r.ProjectID == id {
			delete(s.data.ScanRuns, rid)
		}
	}
	for k, st := range s.data.ScanSettings {
		if st.ProjectID == id {
			delete(s.data.ScanSettings, k)
		}
	}
	for k, t := range s.data.ScanTemplates {
		if t.ProjectID == id {
			delete(s.data.ScanTemplates, k)
		}
	}
	var goals []string
	for gid, g := range s.data.Goals {
		if g.ProjectID == id {
			goals = append(goals, gid)
			delete(s.data.Goals, gid)
			delete(s.data.GoalChats, gid)
		}
	}
	for did, d := range s.data.Deploys {
		if d.ProjectID == id {
			delete(s.data.Deploys, did)
		}
	}
	delete(s.data.Projects, id)
	for owner := range s.data.ProjectChats {
		if strings.HasPrefix(owner, id+":") {
			delete(s.data.ProjectChats, owner)
		}
	}
	err := s.writeLocked(func(tx *sql.Tx) error {
		for _, t := range todos {
			if err := setChat(tx, chatTodo, t.ID, org, nil); err != nil {
				return err
			}
		}
		for _, gid := range goals {
			if err := setChat(tx, chatGoal, gid, org, nil); err != nil {
				return err
			}
		}
		for _, table := range []string{"todos", "scan_runs", "scan_settings", "scan_templates", "webhooks",
			"tracker_projects", "tracker_links", "project_events", "goals", "deploys", "environment_changes", "environment_upgrade_notes", "release_builds"} {
			if _, err := tx.Exec("DELETE FROM "+table+" WHERE project_id = ?", id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec("DELETE FROM chat_messages WHERE kind = ? AND substr(owner_id, 1, length(?2) + 1) = ?2 || ':'", chatProject, id); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM past_chats WHERE project_id = ?", id); err != nil {
			return err
		}
		// Its stars go with it (see starred.go).
		if _, err := tx.Exec("DELETE FROM starred_projects WHERE org_id = ? AND project_key = ?", org, id); err != nil {
			return err
		}
		// Planning cards outlive their project: they become the org's.
		if _, err := tx.Exec("UPDATE planning_cards SET project_id = '' WHERE project_id = ?", id); err != nil {
			return err
		}
		return deleteRow(tx, "projects", id)
	})
	if err != nil {
		return todos, err
	}
	s.orgs.Delete(id)
	s.emitTo(org, model.EvProjectDeleted, id, "", nil)
	return todos, nil
}

// ToolAllowed reports whether tool is on the project's always-allowed list.
func (s *Store) ToolAllowed(projectID, tool string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.data.Projects[projectID]
	return ok && slices.Contains(p.AllowedTools, tool)
}

// AllowTool adds tool to the project's always-allowed list.
func (s *Store) AllowTool(projectID, tool string) error {
	_, err := s.UpdateProject(projectID, func(p *model.Project) error {
		if !slices.Contains(p.AllowedTools, tool) {
			p.AllowedTools = append(append([]string(nil), p.AllowedTools...), tool)
		}
		return nil
	})
	return err
}

// ---- Todos ----

func (s *Store) CreateTodo(t model.Todo) (model.Todo, error) {
	return s.createTodo(t, model.StatusDraft)
}

// CreateQueuedTodo is CreateTodo for a todo that is queued from the start,
// never seen as a draft: a hub reads a draft task on its runner as one
// canceled there.
func (s *Store) CreateQueuedTodo(t model.Todo) (model.Todo, error) {
	return s.createTodo(t, model.StatusQueued)
}

func (s *Store) createTodo(t model.Todo, status model.TodoStatus) (model.Todo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.data.Projects[t.ProjectID]; !ok {
		return t, ErrNotFound
	}
	t.ID = NewID()
	t.Status = status
	t.CreatedAt = time.Now()
	if !t.CreatedAt.After(s.lastTodoAt) {
		t.CreatedAt = s.lastTodoAt.Add(time.Microsecond)
	}
	s.lastTodoAt = t.CreatedAt
	t.UpdatedAt = t.CreatedAt
	t.QueuedAt = nil
	if status == model.StatusQueued {
		at := t.CreatedAt
		t.QueuedAt = &at
	}
	t.DependsOn = model.UniqueIDs(t.DependsOn)
	t.BuildsOn = strings.TrimSpace(t.BuildsOn)
	if err := s.checkDepsLocked(t); err != nil {
		return t, err
	}
	t.ParentID = strings.TrimSpace(t.ParentID)
	if err := s.checkParentLocked(t); err != nil {
		return t, err
	}
	if t.IsParent() && status != model.StatusDraft {
		return t, fmt.Errorf("%w: a parent never runs, so it can't be queued", ErrBadParent)
	}
	t.RunOnNote = ""
	s.recheckRunOnLocked(nil, &t) // a copy's runner may not take its new owner's work
	s.data.Todos[t.ID] = &t
	if err := s.writeLocked(func(tx *sql.Tx) error { return putTodo(tx, &t) }); err != nil {
		return t, err
	}
	s.emit(model.EvTodoUpdated, t.ProjectID, t.ID, t)
	return t, nil
}

func (s *Store) GetTodo(id string) (model.Todo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.data.Todos[id]
	if !ok {
		return model.Todo{}, ErrNotFound
	}
	return *t, nil
}

// ListTodos returns a project's todos in queue order (model.QueueBefore:
// prioritised ones by priority then age, then unprioritised ones by age).
// An empty status list means all statuses.
func (s *Store) ListTodos(projectID string, statuses ...model.TodoStatus) []model.Todo {
	return s.listTodos(func(p string) bool { return projectID == "" || p == projectID }, statuses...)
}

// RunnerLoad counts the todos in one of statuses by the runner they are on
// (runner id → count; todos on no runner are left out). It walks the todos
// once without copying or sorting them, so the dispatcher can weigh runners
// cheaply however many todos the store holds.
func (s *Store) RunnerLoad(statuses ...model.TodoStatus) map[string]int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := map[string]int{}
	for _, t := range s.data.Todos {
		if t.Runner != "" && slices.Contains(statuses, t.Status) {
			out[t.Runner]++
		}
	}
	return out
}

// RunnerLoadBy is RunnerLoad counted by status (status → runner id →
// count), from one walk of the todos. Every status asked for has a map,
// empty when no todo is in it.
func (s *Store) RunnerLoadBy(statuses ...model.TodoStatus) map[model.TodoStatus]map[string]int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[model.TodoStatus]map[string]int, len(statuses))
	for _, st := range statuses {
		out[st] = map[string]int{}
	}
	for _, t := range s.data.Todos {
		if m, ok := out[t.Status]; ok && t.Runner != "" {
			m[t.Runner]++
		}
	}
	return out
}

// RunnerLoadWhere is RunnerLoadBy for the todos keep accepts (nil: all).
// keep is called under the store's read lock with the stored todo: it must
// only read it, and must not call the store.
func (s *Store) RunnerLoadWhere(keep func(t *model.Todo) bool, statuses ...model.TodoStatus) map[model.TodoStatus]map[string]int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[model.TodoStatus]map[string]int, len(statuses))
	for _, st := range statuses {
		out[st] = map[string]int{}
	}
	for _, t := range s.data.Todos {
		if m, ok := out[t.Status]; ok && t.Runner != "" && (keep == nil || keep(t)) {
			m[t.Runner]++
		}
	}
	return out
}

// RunnerTodos returns the todos on runner in one of statuses, in no order.
// It walks the todos once and copies only that runner's, so it stays cheap
// however many todos the store holds.
func (s *Store) RunnerTodos(runner string, statuses ...model.TodoStatus) []model.Todo {
	if runner == "" {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []model.Todo
	for _, t := range s.data.Todos {
		if t.Runner == runner && slices.Contains(statuses, t.Status) {
			out = append(out, *t)
		}
	}
	return out
}

// listTodos is ListTodos for the todos whose project keep accepts: it
// filters before copying and sorting, so a narrow list stays cheap however
// many todos the store holds.
func (s *Store) listTodos(keep func(projectID string) bool, statuses ...model.TodoStatus) []model.Todo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []model.Todo
	for _, t := range s.data.Todos {
		if !keep(t.ProjectID) {
			continue
		}
		if len(statuses) > 0 && !slices.Contains(statuses, t.Status) {
			continue
		}
		out = append(out, *t)
	}
	sort.Slice(out, func(i, j int) bool { return model.QueueBefore(out[i], out[j]) })
	return out
}

// ErrSkip is what an UpdateTodo fn returns to leave the todo as it is:
// nothing is written or broadcast, and UpdateTodo returns the todo
// unchanged with ErrSkip, for callers that care whether it was changed.
var ErrSkip = errors.New("nothing to change")

// UpdateTodo applies fn to a copy of the todo. If fn changes Status the
// transition is validated. A run it starts of a task with an EditedBy is
// theirs (model.Todo.EditedBy). The todo is persisted and broadcast. fn
// returns ErrSkip to change nothing.
func (s *Store) UpdateTodo(id string, fn func(*model.Todo) error) (model.Todo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.data.Todos[id]
	if !ok {
		return model.Todo{}, ErrNotFound
	}
	cp := clone(*t)
	if err := fn(&cp); err != nil {
		return *t, err
	}
	if cp.Status != t.Status && t.Reviewing {
		return *t, ErrReviewing
	}
	if cp.Status != t.Status && t.IsParent() {
		return *t, fmt.Errorf("%w: a parent never runs; queue or change its tasks instead", ErrBadParent)
	}
	if cp.Status != t.Status && !model.CanTransition(t.Status, cp.Status) {
		return *t, model.ErrInvalidTransition{From: t.Status, To: cp.Status}
	}
	cp.Kind = t.Kind // set when it is created, never changed
	if cp.ParentID != t.ParentID {
		cp.ParentID = strings.TrimSpace(cp.ParentID)
		cp.ID, cp.ProjectID = t.ID, t.ProjectID
		if err := s.checkParentLocked(cp); err != nil {
			return *t, err
		}
	}
	if !slices.Equal(cp.DependsOn, t.DependsOn) || cp.BuildsOn != t.BuildsOn {
		cp.DependsOn = model.UniqueIDs(cp.DependsOn)
		cp.BuildsOn = strings.TrimSpace(cp.BuildsOn)
		cp.ID, cp.ProjectID = t.ID, t.ProjectID
		if err := s.checkDepsLocked(cp); err != nil {
			return *t, err
		}
	}
	if cp.Status != model.StatusQueued {
		cp.Rejoin = false // only a queued todo waits to rejoin its runner
		cp.Retry = false  // or for a place to retry in
	}
	if cp.Status != model.StatusInProgress {
		cp.Checking = false // only a running todo runs its checks
	}
	if cp.Status != model.StatusMerging {
		cp.MergeStep = nil // only a merging todo has a place in the merge queue
	}
	if cp.Status == model.StatusQueued && (t.Status != model.StatusQueued || cp.QueuedAt == nil) {
		now := time.Now() // its wait for a preferred runner starts now (model.Todo.Prefers)
		cp.QueuedAt = &now
	}
	if cp.EditedBy != 0 && runStarts(*t, cp) {
		// Dash starts a run of a task a member who isn't its owner changed
		// (a person starting it clears EditedBy first, see OrgStore): the
		// run is theirs too, so it doesn't run their text on the owner's
		// own runner.
		cp.RunBy, cp.EditedBy = cp.EditedBy, 0
	}
	s.recheckRunOnLocked(t, &cp) // its owners may have changed
	if r, ok := model.EndReview(*t, cp, time.Now()); ok {
		cp.Reviews = append(cp.Reviews, r)
	}
	cp.ID, cp.ProjectID, cp.UpdatedAt = t.ID, t.ProjectID, time.Now()
	s.data.Todos[id] = &cp
	if err := s.writeLocked(func(tx *sql.Tx) error { return putTodo(tx, &cp) }); err != nil {
		return cp, err
	}
	if cp.Status == model.StatusFailed && t.Status != model.StatusFailed {
		metrics.TasksFailed.Inc()
	}
	s.emit(model.EvTodoUpdated, cp.ProjectID, cp.ID, cp)
	if cp.Status != t.Status || cp.ParentID != t.ParentID {
		s.settleParentsLocked(t.ParentID, cp.ParentID) // a child merged, or left
	}
	return cp, nil
}

// SetStatus is a convenience wrapper around UpdateTodo.
func (s *Store) SetStatus(id string, to model.TodoStatus, errMsg string) (model.Todo, error) {
	return s.UpdateTodo(id, statusFn(to, errMsg))
}

// statusFn is SetStatus's change of a todo.
func statusFn(to model.TodoStatus, errMsg string) func(*model.Todo) error {
	return func(t *model.Todo) error {
		t.Status = to
		t.Error = errMsg
		if to == model.StatusInProgress {
			t.StartedNow = t.StartNow // Start now is used up by this run
		}
		if to != model.StatusQueued {
			t.Paused, t.Waiting, t.StartNow = false, "", false
		}
		now := time.Now()
		switch to {
		case model.StatusInProgress:
			t.StartedAt, t.FinishedAt = &now, nil
		case model.StatusReview, model.StatusFailed, model.StatusMerged:
			t.FinishedAt = &now
		}
		return nil
	}
}

// DeleteTodo deletes a task. The issues of a task made from reported
// issues (its Finding) go with it: a later report of one adds a draft again.
func (s *Store) DeleteTodo(id string) (model.Todo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.data.Todos[id]
	if !ok {
		return model.Todo{}, ErrNotFound
	}
	delete(s.data.Todos, id)
	delete(s.data.TodoChats, id)
	// Forget the deleted todo in the dependencies of others, and in those
	// building on it (they start fresh, with their full prompt). A deleted
	// parent's children stand alone again.
	var changed []*model.Todo
	for oid, o := range s.data.Todos {
		if i := slices.Index(o.DependsOn, id); i >= 0 || o.BuildsOn == id || o.ParentID == id {
			cp := clone(*o)
			if i >= 0 {
				cp.DependsOn = slices.Delete(cp.DependsOn, i, i+1)
			}
			if cp.BuildsOn == id {
				cp.BuildsOn = ""
			}
			if cp.ParentID == id {
				cp.ParentID = ""
			}
			cp.UpdatedAt = time.Now()
			s.data.Todos[oid] = &cp
			changed = append(changed, &cp)
		}
	}
	err := s.writeLocked(func(tx *sql.Tx) error {
		if err := deleteRow(tx, "todos", id); err != nil {
			return err
		}
		if err := setChat(tx, chatTodo, id, 0, nil); err != nil {
			return err
		}
		for _, o := range changed {
			if err := putTodo(tx, o); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return *t, err
	}
	s.emit(model.EvTodoDeleted, t.ProjectID, id, nil)
	for _, o := range changed {
		s.emit(model.EvTodoUpdated, o.ProjectID, o.ID, *o)
	}
	s.settleParentsLocked(t.ParentID) // its last open child gone, it closes
	return *t, nil
}

// checkDepsLocked validates t.DependsOn and t.BuildsOn against the stored
// todos: each must exist in t's project, not be t, and not (transitively)
// wait for t.
func (s *Store) checkDepsLocked(t model.Todo) error {
	if id := t.BuildsOn; id != "" {
		if id == t.ID {
			return fmt.Errorf("%w: a task can't build on itself", ErrBadDependency)
		}
		d, ok := s.data.Todos[id]
		if !ok {
			return fmt.Errorf("%w: no task %q to build on", ErrBadDependency, id)
		}
		if d.ProjectID != t.ProjectID {
			return fmt.Errorf("%w: task %q, to build on, is in another project", ErrBadDependency, id)
		}
	}
	for _, id := range t.DependsOn {
		if id == t.ID {
			return fmt.Errorf("%w: a task can't depend on itself", ErrBadDependency)
		}
		d, ok := s.data.Todos[id]
		if !ok {
			return fmt.Errorf("%w: no task %q", ErrBadDependency, id)
		}
		if d.ProjectID != t.ProjectID {
			return fmt.Errorf("%w: task %q is in another project", ErrBadDependency, id)
		}
	}
	// A cycle needs a path from one of t's dependencies back to t.
	id, ok := closesCycle(t.ID, waitsFor(t), func(id string) []string {
		if d, ok := s.data.Todos[id]; ok {
			return waitsFor(*d)
		}
		return nil
	})
	if !ok {
		return nil
	}
	title := s.data.Todos[id].Title
	if title == "" {
		title = id
	}
	return fmt.Errorf("%w: %q already waits for this task, which would make a cycle", ErrBadDependency, title)
}

// waitsFor is the ids of the todos t waits for: its dependencies and the
// one it builds on.
func waitsFor(t model.Todo) []string {
	if t.BuildsOn == "" {
		return t.DependsOn
	}
	return append(slices.Clip(t.DependsOn), t.BuildsOn)
}

// ---- Chat ----

// copyChat is a copy of the chat m[owner], never nil.
func copyChat(m map[string][]model.ChatMessage, owner string) []model.ChatMessage {
	return append([]model.ChatMessage{}, m[owner]...)
}

// allChats are copies of every chat in m, in no order.
func allChats(m map[string][]model.ChatMessage) [][]model.ChatMessage {
	out := make([][]model.ChatMessage, 0, len(m))
	for _, msgs := range m {
		out = append(out, append([]model.ChatMessage(nil), msgs...))
	}
	return out
}

// appendChatLocked adds msgs to the end of the chat (*m)[owner] of the
// given kind in org, in memory and in the database. The caller holds s.mu
// for writing.
func (s *Store) appendChatLocked(m *map[string][]model.ChatMessage, kind, owner string, org int64, msgs ...model.ChatMessage) error {
	if *m == nil {
		*m = map[string][]model.ChatMessage{}
	}
	prev := (*m)[owner]
	next := append(slices.Clip(prev), msgs...)
	(*m)[owner] = next
	return s.writeLocked(func(tx *sql.Tx) error {
		for i := len(prev); i < len(next); i++ {
			if err := putChatMessage(tx, kind, owner, org, i, next[i]); err != nil {
				return err
			}
		}
		return nil
	})
}

// mainChatOwner is the owner_id of a user's general chat in an org.
func mainChatOwner(org, user int64) string { return fmt.Sprintf("%d:%d", org, user) }

// Chat is user's general chat in org.
func (s *Store) Chat(org, user int64) []model.ChatMessage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return copyChat(s.data.MainChats, mainChatOwner(org, user))
}

// SetChat replaces user's general chat in org (nil clears it).
func (s *Store) SetChat(org, user int64, msgs []model.ChatMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	owner := mainChatOwner(org, user)
	prev := s.data.MainChats[owner]
	if s.data.MainChats == nil {
		s.data.MainChats = map[string][]model.ChatMessage{}
	}
	if len(msgs) == 0 {
		delete(s.data.MainChats, owner)
	} else {
		s.data.MainChats[owner] = append([]model.ChatMessage(nil), msgs...)
	}
	return s.writeLocked(func(tx *sql.Tx) error { return updateChat(tx, chatMain, owner, org, prev, msgs) })
}

// MainChats are every user's general chats, in no order (for cleanup).
func (s *Store) MainChats() [][]model.ChatMessage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return allChats(s.data.MainChats)
}

// projectOrgLocked is the org of a project (0 if there is none).
func (s *Store) projectOrgLocked(projectID string) int64 {
	if p, ok := s.data.Projects[projectID]; ok {
		return p.OrgID
	}
	return 0
}

func (s *Store) TodoChat(todoID string) []model.ChatMessage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return copyChat(s.data.TodoChats, todoID)
}

// SetTodoChat replaces the conversation about a todo (nil clears it).
func (s *Store) SetTodoChat(todoID string, msgs []model.ChatMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.data.Todos[todoID]
	if !ok {
		return ErrNotFound
	}
	org := s.projectOrgLocked(t.ProjectID)
	prev := s.data.TodoChats[todoID]
	if len(msgs) == 0 {
		delete(s.data.TodoChats, todoID)
	} else {
		if s.data.TodoChats == nil {
			s.data.TodoChats = map[string][]model.ChatMessage{}
		}
		s.data.TodoChats[todoID] = append([]model.ChatMessage(nil), msgs...)
	}
	return s.writeLocked(func(tx *sql.Tx) error { return updateChat(tx, chatTodo, todoID, org, prev, msgs) })
}

// AppendTodoChat adds a message to the conversation about a todo.
func (s *Store) AppendTodoChat(todoID string, msg model.ChatMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.data.Todos[todoID]
	if !ok {
		return ErrNotFound
	}
	return s.appendChatLocked(&s.data.TodoChats, chatTodo, todoID, s.projectOrgLocked(t.ProjectID), msg)
}

// projectChatOwner is the owner_id of user's chat about a project.
func projectChatOwner(projectID string, user int64) string {
	return fmt.Sprintf("%s:%d", projectID, user)
}

// ProjectChat is user's own chat about a project. Each member of the
// project's org has their own; nobody else can read it.
func (s *Store) ProjectChat(projectID string, user int64) []model.ChatMessage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return copyChat(s.data.ProjectChats, projectChatOwner(projectID, user))
}

// AppendProjectChat adds msgs to the end of user's chat about a project. It
// never takes a message out: a turn saves what it added, after whatever
// another of the user's devices saved meanwhile.
func (s *Store) AppendProjectChat(projectID string, user int64, msgs ...model.ChatMessage) error {
	if len(msgs) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.data.Projects[projectID]
	if !ok {
		return ErrNotFound
	}
	err := s.appendChatLocked(&s.data.ProjectChats, chatProject, projectChatOwner(projectID, user), p.OrgID, msgs...)
	if err == nil {
		s.projectChatChangedLocked(p, user)
	}
	return err
}

// RewindProjectChat keeps the first keep messages of user's chat about a
// project and takes out the rest (the last turn, to send it again edited or
// retried), if the chat still has n messages. It reports false, changing
// nothing, when it doesn't: another of the user's devices changed it.
func (s *Store) RewindProjectChat(projectID string, user int64, n, keep int) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.data.Projects[projectID]
	if !ok {
		return false, ErrNotFound
	}
	owner := projectChatOwner(projectID, user)
	prev := s.data.ProjectChats[owner]
	if len(prev) != n || keep < 0 || keep > n {
		return false, nil
	}
	if keep == n {
		return true, nil
	}
	next := append([]model.ChatMessage(nil), prev[:keep]...)
	if keep == 0 {
		delete(s.data.ProjectChats, owner)
	} else {
		s.data.ProjectChats[owner] = next
	}
	err := s.writeLocked(func(tx *sql.Tx) error { return updateChat(tx, chatProject, owner, p.OrgID, prev, next) })
	if err == nil {
		s.projectChatChangedLocked(p, user)
	}
	return err == nil, err
}

// projectChatChangedLocked tells user's open dashboards that their chat
// about p changed (EvProjectChat), and nobody else. The caller holds the lock.
func (s *Store) projectChatChangedLocked(p *model.Project, user int64) {
	if s.pub != nil && user != 0 {
		s.pub.Publish(model.Event{Type: model.EvProjectChat, ProjectID: p.ID, Time: time.Now(), OrgID: orgOrNone(p.OrgID), UserID: user})
	}
}

// orgOrNone is org, or -1 for a record without one (see emitTo).
func orgOrNone(org int64) int64 {
	if org == 0 {
		return -1
	}
	return org
}

// ProjectChats are every user's chats about every project, in no order (for cleanup).
func (s *Store) ProjectChats() [][]model.ChatMessage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return allChats(s.data.ProjectChats)
}

// clone copies a todo deeply enough that changing the copy (including the
// structs and slices it points to) never touches the stored original.
func clone(t model.Todo) model.Todo {
	cp := t
	cp.Feedback = append([]string(nil), t.Feedback...)
	cp.Comments = slices.Clone(t.Comments)
	for i, c := range cp.Comments {
		if c.GitHub != nil {
			g := *c.GitHub
			cp.Comments[i].GitHub = &g
		}
	}
	cp.ReviewFiles = slices.Clone(t.ReviewFiles)
	cp.Viewed = slices.Clone(t.Viewed)
	cp.Reviews = slices.Clone(t.Reviews)
	cp.Tags = slices.Clone(t.Tags)
	cp.Prefers = slices.Clone(t.Prefers)
	cp.Finding = t.Finding.Clone()
	cp.DependsOn = append([]string(nil), t.DependsOn...)
	cp.Attachments = append([]model.Attachment(nil), t.Attachments...)
	cp.Screenshots = t.Screenshots.Clone()
	cp.ConflictNoted = append([]string(nil), t.ConflictNoted...)
	cp.Links = model.CloneLinks(t.Links)
	if t.Conflicts != nil {
		cp.Conflicts = make([]model.Conflict, len(t.Conflicts))
		for i, c := range t.Conflicts {
			c.Files = append([]string(nil), c.Files...)
			cp.Conflicts[i] = c
		}
	}
	if t.Worktree != nil {
		w := *t.Worktree
		cp.Worktree = &w
	}
	if t.Checks != nil {
		c := *t.Checks
		cp.Checks = &c
	}
	if t.PR != nil {
		pr := *t.PR
		pr.Checks = append([]model.PRCheck(nil), t.PR.Checks...)
		pr.Posted = slices.Clone(t.PR.Posted)
		if t.PR.Reply != nil {
			r := *t.PR.Reply
			r.Reviewers = append([]string(nil), r.Reviewers...)
			r.Items = append([]model.PRReplyItem(nil), r.Items...)
			pr.Reply = &r
		}
		cp.PR = &pr
	}
	if t.Revert != nil {
		r := *t.Revert
		cp.Revert = &r
	}
	if t.ExternalRef != nil {
		r := *t.ExternalRef
		cp.ExternalRef = &r
	}
	if t.GoalNote != nil {
		n := *t.GoalNote
		cp.GoalNote = &n
	}
	return cp
}

// BackfillHubCheckouts is a runner's one-time upgrade to finding its hub's
// projects by id (a HubProjectID with HubCheckout set). Before, a project
// was the hub's when it had a HubProjectID and its folder was under
// <projects>/hub/: those (legacy reports true for them) stay the hub's
// where they are, worktrees and task branches and all, marked HubLegacy;
// any other project with a HubProjectID wasn't the hub's under the old
// rule and stays unmarked (and so isn't the hub's; nothing is cleared, so
// a runner started once with another -projects folder loses nothing).
// Projects with HubCheckout set are left alone, so running it again
// changes nothing. It returns the names of the projects it marked.
func (s *Store) BackfillHubCheckouts(legacy func(model.Project) bool) ([]string, error) {
	var marked []string
	for _, p := range s.ListProjects() {
		if p.HubProjectID == "" || p.HubCheckout != "" || !legacy(p) {
			continue
		}
		if _, err := s.UpdateProject(p.ID, func(x *model.Project) error {
			if x.HubProjectID != "" && x.HubCheckout == "" {
				x.HubCheckout = model.HubLegacy
			}
			return nil
		}); err != nil {
			return marked, err
		}
		marked = append(marked, p.Name)
	}
	return marked, nil
}

// DefaultMergeModes gives every project whose user didn't choose how its
// work lands (model.Project.MergeModeSet) the default: pull requests for a
// GitHub repository (when gh, whether this Dash has the GitHub CLI, or the
// project's runners can open them), else merging locally. A runner's clone
// of a hub's project is left alone: it lands the way the hub says. Tasks
// with a pull request already open are followed until it closes, whatever
// the mode. It returns the names of the projects it changed.
func (s *Store) DefaultMergeModes(gh bool) ([]string, error) {
	var names []string
	for _, p := range s.ListProjects() {
		if p.MergeModeSet || p.HubProjectID != "" || p.MergeMode == p.DefaultMergeMode(gh) {
			continue
		}
		changed := false
		if _, err := s.UpdateProject(p.ID, func(x *model.Project) error {
			if x.MergeModeSet || x.HubProjectID != "" {
				return nil
			}
			mode := x.DefaultMergeMode(gh)
			changed = x.MergeMode != mode
			x.MergeMode = mode
			return nil
		}); err != nil {
			return names, err
		}
		if changed {
			names = append(names, p.Name)
		}
	}
	return names, nil
}
