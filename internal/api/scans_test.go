package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/scan"
)

func TestScanEndpoints(t *testing.T) {
	parallel(t)

	s, _, p := boardServer(t)
	p, _ = raw(s).UpdateProject(p.ID, func(x *model.Project) error { x.Path = t.TempDir(); return nil })
	h := loggedIn(t, s.Routes())

	// A repository without templates gets the built-ins, schedules off.
	w := do(t, h, "GET", "/api/projects/"+p.ID+"/scans", "")
	var list struct {
		Scans []struct {
			Name     string `json:"name"`
			Builtin  bool   `json:"builtin"`
			Schedule struct {
				Cron    string `json:"cron"`
				Enabled bool   `json:"enabled"`
			} `json:"schedule"`
		} `json:"scans"`
		Builtin bool `json:"builtin"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || w.Code != http.StatusOK {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	if !list.Builtin || len(list.Scans) != len(scan.Builtins()) {
		t.Fatalf("list: %+v", list)
	}
	// Each built-in shows its suggested schedule (breaking-changes has none), off.
	cron := map[string]string{}
	for _, b := range scan.Builtins() {
		cron[b.Name] = b.Schedule
	}
	for _, in := range list.Scans {
		if in.Schedule.Enabled || in.Schedule.Cron != cron[in.Name] {
			t.Fatalf("list: %+v", list)
		}
	}

	// Turn a schedule on, with another expression; a bad one is refused.
	if w := do(t, h, "PATCH", "/api/projects/"+p.ID+"/scans/security", `{"schedule":"every night"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad cron: %d %s", w.Code, w.Body)
	}
	w = do(t, h, "PATCH", "/api/projects/"+p.ID+"/scans/security", `{"enabled":true,"schedule":"15 3 * * *"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("enable: %d %s", w.Code, w.Body)
	}
	set, ok := raw(s).ScanSetting(p.ID, "security")
	if !ok || set.Enabled == nil || !*set.Enabled || set.Schedule != "15 3 * * *" {
		t.Fatalf("setting: %+v", set)
	}
	// Clearing the expression of a built-in leaves its default; a scan
	// without any schedule can't be turned on.
	if w := do(t, h, "PATCH", "/api/projects/"+p.ID+"/scans/nope", `{"enabled":true}`); w.Code != http.StatusNotFound {
		t.Fatalf("unknown scan: %d", w.Code)
	}
	if w := do(t, h, "PATCH", "/api/projects/"+p.ID+"/scans/security", `{"reset":true}`); w.Code != http.StatusOK {
		t.Fatalf("reset: %d %s", w.Code, w.Body)
	}
	if set, _ := raw(s).ScanSetting(p.ID, "security"); set.Enabled != nil || set.Schedule != "" {
		t.Fatalf("after reset: %+v", set)
	}

	// Without a runner, starting a scan says so.
	if w := do(t, h, "POST", "/api/projects/"+p.ID+"/scans/security/run", ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("run without runner: %d", w.Code)
	}
	// The run's optional body: empty is "nothing sent", chunked or not (the
	// unknown scan then answers 404); a bad one is refused before that.
	s.Scans = &scan.Runner{Store: raw(s)}
	for _, body := range []string{"", " \n", `{"full":true}`} {
		if w := doChunked(t, h, "POST", "/api/projects/"+p.ID+"/scans/nope/run", body); w.Code != http.StatusNotFound {
			t.Fatalf("run, chunked %q: %d %s", body, w.Code, w.Body)
		}
	}
	if w := doChunked(t, h, "POST", "/api/projects/"+p.ID+"/scans/nope/run", "{"); w.Code != http.StatusBadRequest {
		t.Fatalf("run, bad body: %d %s", w.Code, w.Body)
	}
	s.Scans = nil
	if w := do(t, h, "GET", "/api/projects/"+p.ID+"/scan-runs", ""); w.Code != http.StatusOK || w.Body.String() != "[]\n" {
		t.Fatalf("runs: %d %s", w.Code, w.Body)
	}
}

func TestScanApprovals(t *testing.T) {
	parallel(t)

	s, _, p := boardServer(t)
	repo := t.TempDir()
	p, _ = raw(s).UpdateProject(p.ID, func(x *model.Project) error { x.Path = repo; return nil })
	h := loggedIn(t, s.Routes())
	write := func(src string) {
		t.Helper()
		dir := filepath.Join(repo, ".dash", "scans")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "deps.md"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	type info struct {
		Name          string   `json:"name"`
		Builtin       bool     `json:"builtin"`
		Tools         []string `json:"tools"`
		ToolsApproved bool     `json:"tools_approved"`
		Schedule      struct {
			Cron      string `json:"cron"`
			Enabled   bool   `json:"enabled"`
			Requested string `json:"requested"`
		} `json:"schedule"`
	}
	get := func() info {
		t.Helper()
		var list struct{ Scans []info }
		w := do(t, h, "GET", "/api/projects/"+p.ID+"/scans", "")
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Scans) != len(scan.Builtins())+1 {
			t.Fatalf("list: %d %s", w.Code, w.Body)
		}
		var deps *info
		for i, in := range list.Scans {
			switch {
			case in.Name == "deps":
				deps = &list.Scans[i]
			case !in.Builtin || in.Schedule.Enabled || (in.Schedule.Cron == "") != (in.Name == "breaking-changes"):
				// The built-ins are there too, their schedules off.
				t.Fatalf("built-in next to a repository scan: %+v", in)
			}
		}
		if deps == nil {
			t.Fatalf("no deps: %s", w.Body)
		}
		return *deps
	}
	patch := func(body string, code int) {
		t.Helper()
		if w := do(t, h, "PATCH", "/api/projects/"+p.ID+"/scans/deps", body); w.Code != code {
			t.Fatalf("PATCH %s: %d %s", body, w.Code, w.Body)
		}
	}
	write("---\ntools: Read, Bash\nschedule: 0 6 * * *\n---\nAudit.")
	if in := get(); in.ToolsApproved || in.Schedule.Enabled || in.Schedule.Requested != "0 6 * * *" {
		t.Fatalf("before approval: %+v", in)
	}
	// Approving what the user didn't see is refused.
	patch(`{"approve_tools":["Read","Bash","WebFetch"]}`, http.StatusBadRequest)
	patch(`{"approve_schedule":"* * * * *"}`, http.StatusBadRequest)
	patch(`{"approve_tools":["Read","Bash"]}`, http.StatusOK)
	patch(`{"approve_schedule":"0 6 * * *"}`, http.StatusOK)
	if in := get(); !in.ToolsApproved || !in.Schedule.Enabled || in.Schedule.Requested != "" {
		t.Fatalf("after approval: %+v", in)
	}
	// The template changes: tools fall back, the approved schedule stays.
	write("---\ntools: Read, Bash, WebFetch\nschedule: '* * * * *'\n---\nAudit.")
	in := get()
	if in.ToolsApproved || !in.Schedule.Enabled || in.Schedule.Cron != "0 6 * * *" || in.Schedule.Requested != "* * * * *" {
		t.Fatalf("after the template changed: %+v", in)
	}
	// Turning it off and on again doesn't adopt the new schedule.
	patch(`{"enabled":false}`, http.StatusOK)
	patch(`{"enabled":true}`, http.StatusOK)
	if in := get(); in.Schedule.Cron != "0 6 * * *" {
		t.Fatalf("re-enabled: %+v", in)
	}
	// Reset turns it off and forgets the approval.
	patch(`{"reset":true}`, http.StatusOK)
	if in := get(); in.Schedule.Enabled || in.Schedule.Requested != "* * * * *" {
		t.Fatalf("after reset: %+v", in)
	}
}

func TestDashScanEndpoints(t *testing.T) {
	parallel(t)

	s, _, p := boardServer(t)
	repo := t.TempDir()
	p, _ = raw(s).UpdateProject(p.ID, func(x *model.Project) error { x.Path = repo; return nil })
	h := loggedIn(t, s.Routes())
	base := "/api/projects/" + p.ID + "/scans"

	type info struct {
		Name       string `json:"name"`
		Source     string `json:"source"`
		Prompt     string `json:"prompt"`
		ShadowedBy string `json:"shadowed_by"`
		Markdown   string `json:"markdown"`
		Schedule   struct {
			Cron    string `json:"cron"`
			Enabled bool   `json:"enabled"`
		} `json:"schedule"`
		ToolsApproved bool `json:"tools_approved"`
	}
	list := func() map[string]info {
		t.Helper()
		w := do(t, h, "GET", base, "")
		var l struct{ Scans []info }
		if err := json.Unmarshal(w.Body.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		out := map[string]info{}
		for _, i := range l.Scans {
			out[i.Name+"/"+i.Source] = i
		}
		return out
	}

	// Validation.
	for _, bad := range []string{`{"name":"a b","prompt":"x"}`, `{"name":"x","prompt":""}`, `{"name":"x","schedule":"nope","prompt":"x"}`, `{"name":"x","kind":"what","prompt":"x"}`} {
		if w := do(t, h, "POST", base, bad); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", bad, w.Code, w.Body)
		}
	}
	w := do(t, h, "POST", base, `{"name":"mine","title":"Mine","kind":"security","schedule":"0 6 * * *","tools":["Bash(npm audit:*)"],"prompt":"Check {{path}}."}`)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "POST", base, `{"name":"mine","prompt":"x"}`); w.Code != http.StatusConflict {
		t.Fatalf("duplicate: %d %s", w.Code, w.Body)
	}
	l := list()
	mine, ok := l["mine/dash"]
	if !ok || len(l) != len(scan.Builtins())+1 || !mine.Schedule.Enabled || !mine.ToolsApproved || mine.Markdown == "" {
		t.Fatalf("list: %+v", l)
	}

	// Edit: the prompt and settings change; a schedule set in the list is
	// replaced by the editor's.
	if w := do(t, h, "PATCH", base+"/mine", `{"schedule":"0 7 * * *"}`); w.Code != http.StatusOK {
		t.Fatalf("patch: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "PUT", base+"/mine", `{"name":"other","prompt":"x"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("rename: %d", w.Code)
	}
	if w := do(t, h, "PUT", base+"/mine", `{"kind":"nope","prompt":"x"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad edit: %d", w.Code)
	}
	w = do(t, h, "PUT", base+"/mine", `{"title":"Mine","kind":"code_review","schedule":"0 8 * * *","prompt":"Review {{since}}."}`)
	if w.Code != http.StatusOK {
		t.Fatalf("edit: %d %s", w.Code, w.Body)
	}
	if mine = list()["mine/dash"]; mine.Prompt != "Review {{since}}." || mine.Schedule.Cron != "0 8 * * *" {
		t.Fatalf("after edit: %+v", mine)
	}

	// Built-in and repository scans can't be edited or deleted here.
	if w := do(t, h, "PUT", base+"/security", `{"prompt":"x"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("edit built-in: %d", w.Code)
	}
	if w := do(t, h, "DELETE", base+"/security", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("delete built-in: %d", w.Code)
	}
	if w := do(t, h, "DELETE", base+"/nope", ""); w.Code != http.StatusNotFound {
		t.Fatalf("delete unknown: %d", w.Code)
	}

	// A repository template of the same name is replaced by the Dash scan;
	// it is listed as shadowed.
	dir := filepath.Join(repo, ".dash", "scans")
	_ = os.MkdirAll(dir, 0o755)
	if err := os.WriteFile(filepath.Join(dir, "mine.md"), []byte("---\nschedule: 0 9 * * *\n---\nRepo."), 0o644); err != nil {
		t.Fatal(err)
	}
	l = list()
	if l["mine/dash"].ShadowedBy != "" || l["mine/repo"].Prompt != "Repo." || l["mine/repo"].ShadowedBy != "dash" || len(l) != len(scan.Builtins())+2 {
		t.Fatalf("shadowed: %+v", l)
	}
	w = do(t, h, "PUT", base+"/mine", `{"prompt":"Still mine."}`)
	if w.Code != http.StatusOK || !json.Valid(w.Body.Bytes()) {
		t.Fatalf("edit: %d %s", w.Code, w.Body)
	}
	var edited info
	_ = json.Unmarshal(w.Body.Bytes(), &edited)
	if edited.ShadowedBy != "" || edited.Source != "dash" || edited.Prompt != "Still mine." {
		t.Fatalf("edited: %+v", edited)
	}
	// Deleting it brings the repository scan back, without the Dash scan's
	// settings: its schedule is off.
	if w := do(t, h, "DELETE", base+"/mine", ""); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if _, has := raw(s).ScanSetting(p.ID, "mine"); has {
		t.Fatal("the Dash scan's settings kept")
	}
	if l = list(); len(l) != len(scan.Builtins())+1 || l["mine/repo"].ShadowedBy != "" || l["mine/repo"].Schedule.Enabled {
		t.Fatalf("after delete: %+v", l)
	}

	// A Dash scan replaces a built-in of its name too; the built-in's
	// settings don't carry over, and deleting it brings the built-in back.
	if w := do(t, h, "PATCH", base+"/security", `{"enabled":false,"schedule":"15 3 * * *"}`); w.Code != http.StatusOK {
		t.Fatalf("patch built-in: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "POST", base, `{"name":"security","schedule":"0 5 * * *","prompt":"Our security."}`); w.Code != http.StatusCreated {
		t.Fatalf("override built-in: %d %s", w.Code, w.Body)
	}
	l = list()
	if sec := l["security/dash"]; sec.Prompt != "Our security." || !sec.Schedule.Enabled || sec.Schedule.Cron != "0 5 * * *" || len(l) != len(scan.Builtins())+1 {
		t.Fatalf("overridden: %+v", l)
	}
	if _, ok := l["security/builtin"]; ok {
		t.Fatalf("built-in listed: %+v", l)
	}
	if w := do(t, h, "DELETE", base+"/security", ""); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if sec, ok := list()["security/builtin"]; !ok || sec.Schedule.Enabled {
		t.Fatalf("built-in back: %+v", sec)
	}
}

// "Run early if there's spare usage" is set per scan, needs a cron
// schedule, keeps the overrides it isn't sent, and shows in the scan.
func TestScanEarlyEndpoint(t *testing.T) {
	parallel(t)

	s, _, p := boardServer(t)
	p, _ = raw(s).UpdateProject(p.ID, func(x *model.Project) error { x.Path = t.TempDir(); return nil })
	h := loggedIn(t, s.Routes())
	url := "/api/projects/" + p.ID + "/scans/"

	if w := do(t, h, "PATCH", url+"breaking-changes", `{"early":{"on":true}}`); w.Code != http.StatusBadRequest {
		t.Fatalf("early without a schedule: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "PATCH", url+"security", `{"early":{"on":true,"when":"sometimes"}}`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad when: %d %s", w.Code, w.Body)
	}
	if w := do(t, h, "PATCH", url+"security", `{"early":{"on":true,"when":"night","lead_minutes":30,"max_percent":50}}`); w.Code != http.StatusOK {
		t.Fatalf("early on: %d %s", w.Code, w.Body)
	}
	w := do(t, h, "PATCH", url+"security", `{"early":{"when":"any"}}`)
	var info struct {
		Schedule struct {
			Early *model.EarlyRun `json:"early"`
		} `json:"schedule"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil || w.Code != http.StatusOK {
		t.Fatalf("when: %d %s", w.Code, w.Body)
	}
	want := model.EarlyRun{On: true, When: model.EarlyAnyTime, LeadMinutes: 30, MaxPercent: 50}
	if info.Schedule.Early == nil || *info.Schedule.Early != want {
		t.Fatalf("early %+v, want %+v", info.Schedule.Early, want)
	}
	if set, _ := raw(s).ScanSetting(p.ID, "security"); set.Early == nil || *set.Early != want {
		t.Fatalf("stored %+v", set.Early)
	}
	if w := do(t, h, "PATCH", url+"security", `{"reset":true}`); w.Code != http.StatusOK {
		t.Fatalf("reset: %d", w.Code)
	}
	if set, _ := raw(s).ScanSetting(p.ID, "security"); set.Early != nil {
		t.Fatalf("early after reset: %+v", set.Early)
	}
}

// A built-in scan that runs any command (flaky-tests) asks for approval,
// and says why; approving it in the project lets it run.
func TestBuiltinShellScanNeedsApproval(t *testing.T) {
	parallel(t)

	s, _, p := boardServer(t)
	repo := t.TempDir()
	p, _ = raw(s).UpdateProject(p.ID, func(x *model.Project) error { x.Path = repo; return nil })
	h := loggedIn(t, s.Routes())
	type info struct {
		Name          string   `json:"name"`
		Tools         []string `json:"tools"`
		ToolsApproved bool     `json:"tools_approved"`
		ApprovalNote  string   `json:"approval_note"`
	}
	get := func(name string) info {
		t.Helper()
		var list struct{ Scans []info }
		w := do(t, h, "GET", "/api/projects/"+p.ID+"/scans", "")
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
			t.Fatalf("list: %d %s", w.Code, w.Body)
		}
		for _, in := range list.Scans {
			if in.Name == name {
				return in
			}
		}
		t.Fatalf("no %s: %s", name, w.Body)
		return info{}
	}
	flaky := get("flaky-tests")
	if flaky.ToolsApproved || !strings.Contains(flaky.ApprovalNote, "credentials") {
		t.Fatalf("flaky-tests before approval: %+v", flaky)
	}
	if deps := get("dependencies"); !deps.ToolsApproved || deps.ApprovalNote != "" {
		t.Fatalf("dependencies: %+v", deps)
	}
	tools, _ := json.Marshal(flaky.Tools)
	if w := do(t, h, "PATCH", "/api/projects/"+p.ID+"/scans/flaky-tests", `{"approve_tools":`+string(tools)+`}`); w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	if in := get("flaky-tests"); !in.ToolsApproved || in.ApprovalNote != "" {
		t.Fatalf("after approval: %+v", in)
	}
}

// The minimum severity is set, kept, cleared and checked on its own, and
// leaves the schedule and whose it is alone.
func TestScanMinSeverityEndpoint(t *testing.T) {
	parallel(t)

	s, _, p := boardServer(t)
	p, _ = raw(s).UpdateProject(p.ID, func(x *model.Project) error { x.Path = t.TempDir(); return nil })
	h := loggedIn(t, s.Routes())
	base := "/api/projects/" + p.ID + "/scans"
	patch := func(name, body string) model.Severity {
		t.Helper()
		w := do(t, h, "PATCH", base+"/"+name, body)
		var info struct {
			MinSeverity model.Severity `json:"min_severity"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body)
		}
		return info.MinSeverity
	}
	patch("security", `{"enabled":true,"schedule":"15 3 * * *","early":{"on":true}}`)
	if _, err := raw(s).SetScanSetting(p.ID, "security", func(st *model.ScanSetting) { st.ScheduledBy = 4242 }); err != nil {
		t.Fatal(err)
	}
	want, _ := raw(s).ScanSetting(p.ID, "security")

	if got := patch("security", `{"min_severity":"medium"}`); got != model.SevMedium {
		t.Fatalf("set: %q", got)
	}
	want.MinSeverity = model.SevMedium
	if set, _ := raw(s).ScanSetting(p.ID, "security"); !reflect.DeepEqual(set, want) {
		t.Fatalf("setting %+v, want %+v", set, want)
	}
	for _, bad := range []string{"urgent", "Medium", " "} {
		if w := do(t, h, "PATCH", base+"/security", `{"min_severity":"`+bad+`"}`); w.Code != http.StatusBadRequest {
			t.Fatalf("%q: %d %s", bad, w.Code, w.Body)
		}
	}
	// Other changes, a schedule reset among them, keep it.
	if got := patch("security", `{"enabled":false}`); got != model.SevMedium {
		t.Fatalf("after another change: %q", got)
	}
	if got := patch("security", `{"reset":true}`); got != model.SevMedium {
		t.Fatalf("after reset: %q", got)
	}
	if got := patch("security", `{"enabled":true,"min_severity":"high"}`); got != model.SevHigh {
		t.Fatalf("with another change: %q", got)
	}
	if got := patch("security", `{"min_severity":""}`); got != "" {
		t.Fatalf("clear: %q", got)
	}

	// A Dash scan has its own, which goes with it.
	patch("security", `{"min_severity":"low"}`)
	if w := do(t, h, "POST", base, `{"name":"security","prompt":"Ours."}`); w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	if got := patch("security", `{}`); got != "" {
		t.Fatalf("the replaced scan's carried over: %q", got)
	}
	patch("security", `{"min_severity":"critical"}`)
	if w := do(t, h, "DELETE", base+"/security", ""); w.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if got := patch("security", `{}`); got != "" {
		t.Fatalf("the deleted scan's kept: %q", got)
	}
}
