package store

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/klahr/dash/internal/model"
)

// sourceRows are projects as a Dash before environment sources wrote them:
// raw JSON with the old settings, every combination that matters.
var sourceRows = map[string]string{
	"shop": `{"id":"shop","name":"shop","environments":[
		{"name":"dev","deploy_command":"./d","trigger":"merge","require_tests":true},
		{"name":"staging","deploy_command":"set -e\n./s","build_command":"make build\nmake pack","trigger":"release","wait_for_build":true,"final_releases_only":true,"require_tests":true},
		{"name":"production","deploy_command":"./p","trigger":"release","require_live_on":"staging","wait_for_build":true,"approve_role":"admin"},
		{"name":"qa","deploy_command":"./q","trigger":"merge","release_tags_only":true},
		{"name":"demo","deploy_command":"./x","release_tags_only":true,"runs_on":["gpu"]},
		{"name":"manual","deploy_command":"./m","trigger":"manual"},
		{"name":"preview","deploy_command":"./v","trigger":"release","require_live_on":"dev","require_tests":true},
		{"name":"canary","deploy_command":"./c","trigger":" Merge ","require_live_on":"dev"},
		{"name":"late","deploy_command":"./l","trigger":"release","require_live_on":"staging","wait_for_build":true}]}`,
	"fast": `{"id":"fast","name":"fast","environments":[
		{"name":"staging","deploy_command":"./s","trigger":"release"},
		{"name":"production","deploy_command":"./p","trigger":"release","require_live_on":"staging","wait_for_build":true}]}`,
	"newer": `{"id":"newer","name":"newer","environments":[{"name":"production","deploy_command":"./p","source":"releases","auto_deploy":true}]}`,
	"none":  `{"id":"none","name":"none"}`,
}

// sourceMigrated opens a store whose projects were sourceRows before
// 0054_environment_source.sql ran on them.
func sourceMigrated(t *testing.T) (*Store, migration) {
	t.Helper()
	ms, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(ms, func(m migration) bool { return m.name == "0054_environment_source.sql" })
	if i < 0 {
		t.Fatal("no 0054_environment_source.sql")
	}
	path := filepath.Join(t.TempDir(), "dash.db")
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms[:i] {
		if _, err := db.Exec(m.sql); err != nil {
			t.Fatalf("%s: %v", m.name, err)
		}
	}
	if _, err := db.Exec("PRAGMA user_version = " + strconv.Itoa(i)); err != nil {
		t.Fatal(err)
	}
	for id, data := range sourceRows {
		if _, err := db.Exec("INSERT INTO projects (id, data) VALUES (?, ?)", id, data); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	s, err := Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, ms[i]
}

// 0054_environment_source.sql maps the old settings onto sources exactly
// as model.UpgradeLegacy does (what an older client's settings are mapped
// with), merges a build command into the deploy command as
// model.MergeBuildCommand does, records the notes UpgradeLegacy gives,
// leaves an environment with a source alone, drops the old fields from the
// rows, and changes nothing when it runs again.
func TestEnvironmentSourceMigration(t *testing.T) {
	t.Parallel()
	s, m := sourceMigrated(t)
	for id, data := range sourceRows {
		var old model.Project
		if err := json.Unmarshal([]byte(data), &old); err != nil {
			t.Fatal(err)
		}
		wantNotes := model.UpgradeLegacy(old.Environments)
		got, err := s.GetProject(id)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got.Environments, old.Environments) {
			t.Errorf("%s: the migration and UpgradeLegacy disagree:\nSQL %+v\nGo  %+v", id, got.Environments, old.Environments)
		}
		notes, err := s.EnvUpgradeNotes(id)
		if err != nil {
			t.Fatal(err)
		}
		slices.SortFunc(wantNotes, func(a, b model.EnvUpgradeNote) int {
			return strings.Compare(a.Environment+" "+a.Kind, b.Environment+" "+b.Kind)
		})
		if len(notes)+len(wantNotes) > 0 && !reflect.DeepEqual(notes, wantNotes) {
			t.Errorf("%s: notes %+v, UpgradeLegacy's %+v", id, notes, wantNotes)
		}
	}

	// What it comes to, spelled out.
	shop, _ := s.GetProject("shop")
	env := func(name string) model.Environment {
		t.Helper()
		e, ok := shop.Environment(name)
		if !ok {
			t.Fatalf("no %s", name)
		}
		return e
	}
	for _, c := range []struct {
		name, source, from string
		pre, auto, tests   bool
		deploy             string
	}{
		{"dev", model.SourceMain, "", false, true, true, "./d"},
		{"staging", model.SourceReleases, "", false, true, false,
			"# Build (this was the environment's build command): skipped when DASH_ARTIFACT hands over a built artifact\n" +
				"if [ -z \"${DASH_ARTIFACT:-}\" ]; then\n(\nmake build\nmake pack\n) || exit $?\nfi\nset -e\n./s"},
		{"production", model.SourcePromote, "staging", false, false, false, "./p"},
		{"qa", model.SourceReleases, "", true, false, false, "./q"},
		{"demo", model.SourceReleases, "", true, false, false, "./x"},
		{"manual", model.SourceMain, "", false, false, false, "./m"},
		{"preview", model.SourcePromote, "dev", false, false, false, "./v"},
		{"canary", model.SourcePromote, "dev", false, false, false, "./c"},
	} {
		e := env(c.name)
		if e.Source != c.source || e.PromoteFrom != c.from || e.IncludePrereleases != c.pre || e.AutoDeploy != c.auto || e.RequireTests != c.tests || e.DeployCommand != c.deploy {
			t.Errorf("%s: %+v", c.name, e)
		}
	}
	if e := env("production"); e.ApproveRole != model.RoleAdmin {
		t.Errorf("production lost its approval: %+v", e)
	}
	if e := env("demo"); strings.Join(e.RunsOn, ",") != "gpu" {
		t.Errorf("demo lost its labels: %+v", e)
	}
	if e := env("staging"); e.DeployCommand != model.MergeBuildCommand("make build\nmake pack", "set -e\n./s") {
		t.Errorf("the migration's build merge isn't MergeBuildCommand's: %q", e.DeployCommand)
	}
	notes, _ := s.EnvUpgradeNotes("shop")
	var said []string
	for _, n := range notes {
		said = append(said, n.Environment+":"+n.Kind)
	}
	// production and late waited for the build as staging did: each tag
	// deployed to both at the same moment, so it never was live on staging
	// first. canary took merges, never live on dev; qa merges, never tagged.
	// preview deployed release tags live on dev on its own, and promotes by
	// hand now.
	want := []string{"canary:never_deployed", "late:never_deployed", "preview:no_longer_automatic", "preview:tests_dropped",
		"production:never_deployed", "qa:never_deployed", "staging:tests_dropped"}
	if strings.Join(said, " ") != strings.Join(want, " ") {
		t.Errorf("notes:\n got %v\nwant %v", said, want)
	}
	// fast's production waited for the build and staging didn't: it went
	// live on staging first, so release tags did deploy there on their own.
	if notes, _ := s.EnvUpgradeNotes("fast"); len(notes) != 1 || notes[0] != (model.EnvUpgradeNote{Environment: "production", Kind: model.NoteNoLongerAutomatic}) {
		t.Errorf("fast: %+v", notes)
	}
	if newer, _ := s.GetProject("newer"); newer.Environments[0].Source != model.SourceReleases || !newer.Environments[0].AutoDeploy {
		t.Errorf("an environment with a source changed: %+v", newer.Environments)
	}

	// The rows have no old field left.
	rows := map[string]string{}
	for id := range sourceRows {
		var raw string
		if err := s.db.QueryRow("SELECT data FROM projects WHERE id = ?", id).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		rows[id] = raw
		for _, f := range []string{"trigger", "release_tags_only", "final_releases_only", "wait_for_build", "require_live_on", "build_command"} {
			if strings.Contains(raw, `"`+f+`"`) {
				t.Errorf("%s keeps %s: %s", id, f, raw)
			}
		}
	}
	// Again: nothing changes.
	if _, err := s.db.Exec(m.sql); err != nil {
		t.Fatal(err)
	}
	for id, before := range rows {
		var raw string
		_ = s.db.QueryRow("SELECT data FROM projects WHERE id = ?", id).Scan(&raw)
		if raw != before {
			t.Errorf("%s changed on a second run:\n%s\n%s", id, before, raw)
		}
	}
	if again, _ := s.EnvUpgradeNotes("shop"); len(again) != len(notes) {
		t.Errorf("notes on a second run: %+v", again)
	}
}

// A project's org reads its upgrade notes (what deploy settings shows);
// another org gets not found.
func TestOrgEnvUpgradeNotes(t *testing.T) {
	t.Parallel()
	s, _ := sourceMigrated(t)
	// sourceRows name no org: put shop in one, as a real Dash's are.
	const org = int64(7)
	s.orgs.Store("shop", org)
	all, _ := s.EnvUpgradeNotes("shop")
	if notes, err := s.ForOrg(org).EnvUpgradeNotes("shop"); err != nil || len(notes) == 0 || len(notes) != len(all) {
		t.Errorf("shop's org reads %+v, %v; want %+v", notes, err, all)
	}
	if notes, err := s.ForOrg(org + 1).EnvUpgradeNotes("shop"); !errors.Is(err, ErrNotFound) || notes != nil {
		t.Errorf("another org reads shop's notes: %+v, %v", notes, err)
	}
}

// Deleting a project deletes its upgrade notes, and leaves no row naming it
// in any table with a project_id column: a project made later with the same
// id starts clean. Another project's notes stay.
func TestDeleteProjectDeletesUpgradeNotes(t *testing.T) {
	t.Parallel()
	s, _ := sourceMigrated(t)
	if notes, _ := s.EnvUpgradeNotes("shop"); len(notes) == 0 {
		t.Fatal("shop has no upgrade notes to delete")
	}
	if _, err := s.DeleteProject("shop"); err != nil {
		t.Fatal(err)
	}
	if notes, err := s.EnvUpgradeNotes("shop"); err != nil || len(notes) != 0 {
		t.Errorf("shop's notes outlived it: %+v, %v", notes, err)
	}
	if notes, _ := s.EnvUpgradeNotes("fast"); len(notes) != 1 {
		t.Errorf("fast's notes went with shop: %+v", notes)
	}

	rows, err := s.db.Query(`SELECT m.name FROM sqlite_master m, pragma_table_info(m.name) c
		WHERE m.type = 'table' AND c.name = 'project_id'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	rows.Close()
	if !slices.Contains(tables, "environment_upgrade_notes") {
		t.Fatalf("no environment_upgrade_notes among the tables with a project_id: %v", tables)
	}
	for _, table := range tables {
		var n int
		if err := s.db.QueryRow("SELECT COUNT(*) FROM "+table+" WHERE project_id = ?", "shop").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Errorf("%s keeps %d rows of the deleted project", table, n)
		}
	}
}
