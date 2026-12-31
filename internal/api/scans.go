package api

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/scan"
	"github.com/klahr/dash/internal/store"
)

// scanInfo is a scan as the Scans view shows it.
type scanInfo struct {
	scan.Template
	Schedule scan.Schedule `json:"schedule"`
	// MinSeverity is the least severe finding it reports; "" is all.
	MinSeverity model.Severity `json:"min_severity,omitempty"`
	NextRun     *time.Time     `json:"next_run,omitempty"`
	LastRun     *model.ScanRun `json:"last_run,omitempty"`
	// LastReport is the newest run that finished scanning, when the last
	// run did not (it was skipped, failed or is running).
	LastReport *model.ScanRun `json:"last_report,omitempty"`
	Running    string         `json:"running,omitempty"` // id of the run in progress
	// ToolsApproved says the scan runs with the tools its template asks
	// for; false: it asks for tools not approved in Dash and runs read-only.
	ToolsApproved bool `json:"tools_approved"`
	// ApprovedTools is the tool list approved before, when the template
	// asks for others now.
	ApprovedTools []string `json:"approved_tools,omitempty"`
	// ApprovalNote says why a built-in scan asks for approval
	// (scan.ShellApprovalNote); "" when it doesn't.
	ApprovalNote string `json:"approval_note,omitempty"`
	// Markdown is a Dash scan as a repository file, for "Export to repo".
	Markdown string `json:"markdown,omitempty"`
}

func (sv *service) scanInfo(projectID string, t scan.Template) scanInfo {
	set, has := sv.data.ScanSetting(projectID, t.Name)
	info := scanInfo{Template: t, Schedule: scan.Effective(t, set, has)}
	if t.Origin == scan.SourceDash {
		info.Markdown = t.Markdown()
	}
	if t.ShadowedBy != "" {
		// It doesn't run; the settings under its name are the other's.
		info.Schedule = scan.Schedule{Cron: t.Schedule, Default: t.Schedule}
		info.ToolsApproved = true
		return info
	}
	info.MinSeverity = set.MinSeverity
	_, info.ToolsApproved = scan.Tools(t, set, has)
	if !info.ToolsApproved && scan.SandboxTools(t, false) != nil {
		// A runner that runs its own scans in a sandbox needs no approval;
		// a hub can't tell which runner takes the next run.
		if sc := sv.s.Scans; sc != nil && sc.Sandboxed && sc.Remote == nil {
			info.ToolsApproved = true
		} else {
			info.ApprovalNote = scan.ShellApprovalNote
		}
	}
	if !info.ToolsApproved {
		info.ApprovedTools = set.ApprovedTools
	}
	if sv.s.Scheduler != nil {
		if next := sv.s.Scheduler.NextRun(projectID, t); !next.IsZero() {
			info.NextRun = &next
		}
	}
	return info
}

var errScansOff = errors.New("scans are not available on this server")

func (s *Server) listScans(w http.ResponseWriter, r *http.Request) {
	sv, p, ok := s.project(w, r)
	if !ok {
		return
	}
	templates, shadowed, problems := scan.Templates(sv.data, p)
	out := []scanInfo{}
	builtin := false
	for _, t := range templates {
		builtin = builtin || t.Builtin
		info := sv.scanInfo(p.ID, t)
		if last, ok := sv.data.LastScanRun(p.ID, t.Name, nil); ok {
			info.LastRun = &last
			if last.Status != model.ScanSucceeded {
				if rep, ok := sv.data.LastScanRun(p.ID, t.Name, func(r model.ScanRun) bool { return r.Status == model.ScanSucceeded }); ok {
					info.LastReport = &rep
				}
			}
		}
		if s.Scans != nil {
			info.Running, _ = s.Scans.Running(p.ID, t.Name)
		}
		out = append(out, info)
	}
	for _, t := range shadowed {
		out = append(out, sv.scanInfo(p.ID, t))
	}
	if problems == nil {
		problems = []scan.Problem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"scans": out, "problems": problems, "dir": scan.Dir,
		"builtin": builtin,
	})
}

func (s *Server) runScan(w http.ResponseWriter, r *http.Request) {
	sv, _, ok := s.project(w, r)
	if !ok {
		return
	}
	if s.Scans == nil {
		writeErr(w, errScansOff)
		return
	}
	// An optional body: {"full": true} asks a since_last_scan scan for a
	// full pass (it looks at everything, not only what changed).
	var req struct {
		Full bool `json:"full"`
	}
	if err := decodeOptional(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	run, err := s.Scans.Start(r.PathValue("pid"), r.PathValue("name"), "manual", scan.StartOpts{By: sv.c.User, Full: req.Full})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, run)
}

// scanUpdate is what updateScan is sent: each field set changes the scan's
// setting, the others are kept.
type scanUpdate struct {
	Enabled         *bool     `json:"enabled"`
	Schedule        *string   `json:"schedule"`
	Reset           bool      `json:"reset"`
	ApproveTools    *[]string `json:"approve_tools"`
	ApproveSchedule *string   `json:"approve_schedule"`
	// MinSeverity is the least severe finding to report; "" is all.
	MinSeverity *model.Severity `json:"min_severity"`
	Early       *struct {
		On          *bool   `json:"on"`
		When        *string `json:"when"`
		LeadMinutes *int    `json:"lead_minutes"`
		MaxPercent  *int    `json:"max_percent"`
	} `json:"early"`
}

// updateScan turns a scan's schedule on or off or changes its expression;
// reset goes back to the template's. For a repository template it also
// approves the tools and schedule the template asks for: approve_tools and
// approve_schedule name exactly what the user saw, and are refused if the
// template asks for something else by now. approve_tools [] withdraws the
// approval. early changes "Run early if there's spare usage": the fields
// sent, the others kept. min_severity is the least severe finding the scan
// reports; reset leaves it.
func (s *Server) updateScan(w http.ResponseWriter, r *http.Request) {
	sv, p, ok := s.project(w, r)
	if !ok {
		return
	}
	var u scanUpdate
	if err := decode(r, &u); err != nil {
		writeErr(w, err)
		return
	}
	t, ok := scan.FindIn(sv.data, p, r.PathValue("name"))
	if !ok {
		writeErr(w, fmt.Errorf("%w %q", scan.ErrNoScan, r.PathValue("name")))
		return
	}
	if err := u.check(t); err != nil {
		writeErr(w, err)
		return
	}
	user := sv.c.User
	apply := func(st *model.ScanSetting) { u.apply(st, t, user) }
	// Check the outcome before saving it.
	next, _ := sv.data.ScanSetting(p.ID, t.Name)
	apply(&next)
	if err := validScanOutcome(t, next, &u); err != nil {
		writeErr(w, err)
		return
	}
	var err error
	if u.MinSeverity != nil && u == (scanUpdate{MinSeverity: u.MinSeverity}) {
		_, err = sv.data.SetScanMinSeverity(p.ID, t.Name, *u.MinSeverity)
	} else {
		_, err = sv.data.SetScanSetting(p.ID, t.Name, apply)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sv.scanInfo(p.ID, t))
}

// check refuses approvals of tools or a schedule template t no longer asks
// for, a schedule that doesn't parse and an unknown severity. It trims the schedule.
func (u *scanUpdate) check(t scan.Template) error {
	if u.ApproveTools != nil && len(*u.ApproveTools) > 0 && !slices.Equal(*u.ApproveTools, t.Tools) {
		return fmt.Errorf("%w: scan %q asks for other tools by now (%s); reload and approve again", errBadRequest, t.Name, strings.Join(t.Tools, ", "))
	}
	if u.ApproveSchedule != nil && (t.Trusted() || *u.ApproveSchedule == "" || *u.ApproveSchedule != t.Schedule) {
		return fmt.Errorf("%w: scan %q has another schedule by now (%q); reload and approve again", errBadRequest, t.Name, t.Schedule)
	}
	if m := u.MinSeverity; m != nil && *m != "" && !slices.Contains(model.Severities, *m) {
		return fmt.Errorf("%w: unknown min_severity %q (critical, high, medium, low or info; empty for all)", errBadRequest, *m)
	}
	if u.Schedule != nil {
		*u.Schedule = strings.TrimSpace(*u.Schedule)
		if *u.Schedule != "" {
			if _, err := scan.ParseCron(*u.Schedule); err != nil {
				return fmt.Errorf("%w: %w", errBadRequest, err)
			}
		}
	}
	return nil
}

// apply changes st, the setting of template t, as u asks; user is who asks,
// and whose the scan's scheduled runs become.
func (u *scanUpdate) apply(st *model.ScanSetting, t scan.Template, user int64) {
	trusted := t.Trusted()
	if u.Reset {
		st.Enabled, st.Schedule, st.ApprovedSchedule, st.Early = nil, "", "", nil
	}
	if u.Schedule != nil {
		st.Schedule = *u.Schedule
		if st.Schedule == t.Schedule {
			// The template's: for a repository template, typing it in
			// approves it.
			st.Schedule = ""
			if !trusted && t.Schedule != "" {
				st.ApprovedSchedule = t.Schedule
			}
		}
	}
	if u.ApproveSchedule != nil {
		st.Schedule, st.ApprovedSchedule = "", *u.ApproveSchedule
		on := true
		st.Enabled = &on
	}
	if u.Enabled != nil {
		st.Enabled = u.Enabled
		// Turning on a repository template's schedule that was never
		// approved approves the one shown, the template's.
		if *u.Enabled && !trusted && st.Schedule == "" && st.ApprovedSchedule == "" {
			st.ApprovedSchedule = t.Schedule
		}
	}
	if u.ApproveTools != nil {
		st.ApprovedTools = slices.Clone(*u.ApproveTools)
	}
	set(&st.MinSeverity, u.MinSeverity)
	if e := u.Early; e != nil {
		var x model.EarlyRun
		if st.Early != nil {
			x = *st.Early
		}
		set(&x.On, e.On)
		set(&x.When, e.When)
		set(&x.LeadMinutes, e.LeadMinutes)
		set(&x.MaxPercent, e.MaxPercent)
		st.Early = &x
		if *st.Early == (model.EarlyRun{}) {
			st.Early = nil
		}
		if st.ScheduledBy == 0 {
			st.ScheduledBy = user
		}
	}
	if u.Reset || u.Schedule != nil || u.ApproveSchedule != nil || (u.Enabled != nil && *u.Enabled) {
		// Its scheduled runs are theirs: on a hub, on their runners.
		st.ScheduledBy = user
	}
}

// validScanOutcome refuses next, template t's setting after u, when it turns
// on a scan with no schedule or its run-early settings don't hold.
func validScanOutcome(t scan.Template, next model.ScanSetting, u *scanUpdate) error {
	if u.Enabled != nil && *u.Enabled && !scan.Effective(t, next, true).Enabled {
		return fmt.Errorf("%w: scan %q has no schedule; set one first", errBadRequest, t.Name)
	}
	if next.Early == nil {
		return nil
	}
	if err := scan.ValidEarly(*next.Early); err != nil {
		return fmt.Errorf("%w: early: %w", errBadRequest, err)
	}
	if u.Early != nil && next.Early.On && scan.Effective(t, next, true).Cron == "" {
		return fmt.Errorf("%w: scan %q has no schedule; set one before it can run early", errBadRequest, t.Name)
	}
	return nil
}

// scanRequest is a Dash scan as the editor sends it.
type scanRequest struct {
	Name     string   `json:"name"`
	Title    string   `json:"title"`
	Kind     string   `json:"kind"`
	Scope    string   `json:"scope"`
	Path     string   `json:"path"`
	Model    string   `json:"model"`
	Effort   string   `json:"effort"`
	Schedule string   `json:"schedule"`
	Tools    []string `json:"tools"`
	Prompt   string   `json:"prompt"`
}

// customScan checks a Dash scan from the request.
func customScan(projectID string, req scanRequest) (scan.Template, error) {
	t, err := scan.Custom(model.ScanTemplate{
		ProjectID: projectID, Name: req.Name, Title: req.Title, Kind: req.Kind, Scope: req.Scope,
		Path: req.Path, Model: req.Model, Effort: req.Effort, Schedule: req.Schedule,
		Tools: req.Tools, Prompt: req.Prompt,
	})
	if err != nil {
		return t, fmt.Errorf("%w: %w", errBadRequest, err)
	}
	return t, nil
}

// createScan adds a scan written in Dash. Its name may not be another Dash
// scan's; a built-in or repository scan of that name is replaced by it.
func (s *Server) createScan(w http.ResponseWriter, r *http.Request) {
	sv, p, ok := s.project(w, r)
	if !ok {
		return
	}
	var req scanRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	t, err := customScan(p.ID, req)
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err := sv.data.SaveScanTemplate(t.Record(p.ID), true); err != nil {
		writeErr(w, err)
		return
	}
	// It replaces a built-in or repository scan of its name: settings made
	// for that one (a schedule, approvals) don't carry over.
	if _, has := sv.data.ScanSetting(p.ID, t.Name); has {
		if _, err := sv.data.SetScanSetting(p.ID, t.Name, func(st *model.ScanSetting) { *st = model.ScanSetting{} }); err != nil {
			writeErr(w, err)
			return
		}
	}
	writeJSON(w, http.StatusCreated, sv.scanInfo(p.ID, t))
}

// dashScan is the project's Dash scan of the request's name, or an error
// that says why it can't be changed.
func (sv *service) dashScan(r *http.Request) (model.Project, model.ScanTemplate, error) {
	p, err := sv.data.GetProject(r.PathValue("pid"))
	if err != nil {
		return p, model.ScanTemplate{}, err
	}
	name := r.PathValue("name")
	rec, err := sv.data.ScanTemplate(p.ID, name)
	if errors.Is(err, store.ErrNotFound) {
		if other, ok := scan.FindIn(sv.data, p, name); ok {
			return p, rec, fmt.Errorf("%w: scan %q is a %s scan; only scans written in Dash can be changed here (duplicate it instead)", errBadRequest, name, other.Origin)
		}
		return p, rec, fmt.Errorf("%w %q", scan.ErrNoScan, name)
	}
	return p, rec, err
}

// editScan replaces a Dash scan's prompt and settings; its name stays.
func (s *Server) editScan(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	var req scanRequest
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	p, old, err := sv.dashScan(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if req.Name != "" && req.Name != old.Name {
		writeErr(w, fmt.Errorf("%w: a scan can't be renamed; duplicate it instead", errBadRequest))
		return
	}
	req.Name = old.Name
	t, err := customScan(p.ID, req)
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err := sv.data.SaveScanTemplate(t.Record(p.ID), false); err != nil {
		writeErr(w, err)
		return
	}
	if t.Schedule != old.Schedule {
		// A new schedule in the editor replaces one changed in the list.
		if set, has := sv.data.ScanSetting(p.ID, t.Name); has && set.Schedule != "" {
			if _, err := sv.data.SetScanSetting(p.ID, t.Name, func(st *model.ScanSetting) { st.Schedule = "" }); err != nil {
				writeErr(w, err)
				return
			}
		}
	}
	writeJSON(w, http.StatusOK, sv.scanInfo(p.ID, t))
}

// deleteScan forgets a Dash scan. Its runs and the issues it filed stay.
func (s *Server) deleteScan(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	p, rec, err := sv.dashScan(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	// A Dash scan is never shadowed, so the settings under its name are its
	// own: a built-in or repository scan it replaced comes back with none
	// (its schedule off).
	if err := sv.data.DeleteScanTemplate(p.ID, rec.Name, false); err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listScanRuns(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	pid := r.PathValue("pid")
	if _, err := sv.data.GetProject(pid); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, sv.data.ListScanRuns(pid, r.URL.Query().Get("scan")))
}

func (s *Server) scanRunLog(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	run, err := sv.data.GetScanRun(r.PathValue("rid"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if s.Scans == nil {
		writeErr(w, errScansOff)
		return
	}
	// The log is capped as it's written (scan.Runner.LogMaxBytes); stream it
	// rather than read it whole.
	f, err := os.Open(s.Scans.LogPath(run.ID))
	if errors.Is(err, os.ErrNotExist) {
		writeText(w, "")
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.Copy(w, f)
}

func (s *Server) cancelScanRun(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	run, err := sv.data.GetScanRun(r.PathValue("rid"))
	if err != nil {
		writeErr(w, err)
		return
	}
	if s.Scans == nil || !s.Scans.Cancel(run.ID) {
		writeErr(w, fmt.Errorf("%w: the run is not running", errBadRequest))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
