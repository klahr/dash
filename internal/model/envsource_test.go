package model

import (
	"encoding/json"
	"strings"
	"testing"
)

// Every combination of source, pre-releases, on its own and tests is
// valid; what doesn't apply to a source is cleared.
func TestSourceCombinationsValid(t *testing.T) {
	for _, src := range []string{"", SourceMain, " Releases ", SourcePromote} {
		for _, flags := range []int{0, 1, 2, 3, 4, 5, 6, 7} {
			pre, auto, tests := flags&1 != 0, flags&2 != 0, flags&4 != 0
			e := Environment{Name: "b", DeployCommand: "x", Source: src, IncludePrereleases: pre, AutoDeploy: auto, RequireTests: tests, PromoteFrom: "a"}
			envs, err := CleanEnvironments([]Environment{{Name: "a", DeployCommand: "x"}, e})
			if err != nil {
				t.Errorf("%q pre %v auto %v tests %v: %v", src, pre, auto, tests, err)
				continue
			}
			got := envs[1]
			kind := strings.ToLower(strings.TrimSpace(src))
			if kind == "" {
				kind = SourceMain
			}
			if got.Source != kind || got.AutoDeploy != auto ||
				got.IncludePrereleases != (pre && kind == SourceReleases) ||
				got.RequireTests != (tests && kind == SourceMain) ||
				(got.PromoteFrom != "") != (kind == SourcePromote) {
				t.Errorf("%q pre %v auto %v tests %v: cleaned to %+v", src, pre, auto, tests, got)
			}
		}
	}
}

// What deploys on its own, by source.
func TestSourceTriggers(t *testing.T) {
	main := Environment{Name: "dev", AutoDeploy: true}
	rel := Environment{Name: "staging", Source: SourceReleases, AutoDeploy: true}
	relPre := Environment{Name: "beta", Source: SourceReleases, AutoDeploy: true, IncludePrereleases: true}
	prom := Environment{Name: "production", Source: SourcePromote, PromoteFrom: "staging", AutoDeploy: true}
	byHand := Environment{Name: "qa", Source: SourcePromote, PromoteFrom: "staging"}
	if !main.DeploysOnMerge() || main.DeploysRelease(false) || main.DeploysOnPromote("staging") || main.TakesReleasesOnly() {
		t.Errorf("main: %+v", main)
	}
	if rel.DeploysOnMerge() || !rel.DeploysRelease(false) || rel.DeploysRelease(true) || !rel.TakesReleasesOnly() {
		t.Errorf("releases: %+v", rel)
	}
	if !relPre.DeploysRelease(true) {
		t.Errorf("releases with pre-releases: %+v", relPre)
	}
	if prom.DeploysOnMerge() || prom.DeploysRelease(false) || !prom.DeploysOnPromote("staging") || prom.DeploysOnPromote("dev") || prom.PromotesFrom() != "staging" {
		t.Errorf("promote: %+v", prom)
	}
	if byHand.DeploysOnPromote("staging") || byHand.PromotesFrom() != "staging" {
		t.Errorf("promote by hand: %+v", byHand)
	}
	if (Environment{RequireTests: true, Source: SourceReleases}).NeedsTests() || !(Environment{RequireTests: true}).NeedsTests() {
		t.Error("tests count with source main only")
	}
}

// The promote chain must name environments of the project, never itself,
// and never go round in a circle.
func TestSourceValidation(t *testing.T) {
	env := func(name, from string) Environment {
		e := Environment{Name: name, DeployCommand: "x"}
		if from != "" || name == "lone" {
			e.Source, e.PromoteFrom = SourcePromote, from
		}
		return e
	}
	for _, c := range []struct {
		what string
		envs []Environment
		err  string
	}{
		{"a chain", []Environment{env("dev", ""), env("staging", "dev"), env("production", "Staging")}, ""},
		{"a fork", []Environment{env("staging", ""), env("production", "staging"), env("qa", "staging")}, ""},
		{"listed in any order", []Environment{env("production", "staging"), env("staging", "dev"), env("dev", "")}, ""},
		{"from none", []Environment{env("lone", "")}, "name the environment it promotes from"},
		{"from itself", []Environment{env("staging", "staging")}, "can't promote from itself"},
		{"from a missing one", []Environment{env("production", "staging")}, "which the project has no environment named"},
		{"a circle", []Environment{env("dev", ""), env("staging", "production"), env("production", "staging")}, "staging → production → staging"},
		{"a longer circle", []Environment{env("a", "c"), env("b", "a"), env("c", "b")}, "round in a circle"},
	} {
		_, err := CleanEnvironments(c.envs)
		switch {
		case c.err == "" && err != nil:
			t.Errorf("%s: %v", c.what, err)
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("%s: %v, want %q", c.what, err, c.err)
		}
	}
	if _, err := CleanEnvironments([]Environment{{Name: "x", DeployCommand: "x", Source: "push"}}); err == nil {
		t.Error("an unknown source was taken")
	}
}

// An older client's settings (or an older hub's) are read for one release:
// the build command goes into the deploy command, the rest is mapped onto
// the source when the environments are cleaned. They are never written.
func TestLegacySettingsRead(t *testing.T) {
	var envs []Environment
	if err := json.Unmarshal([]byte(`[
		{"name":"staging","deploy_command":"./s","build_command":"make","trigger":"release","final_releases_only":true,"wait_for_build":true},
		{"name":"production","deploy_command":"./p","trigger":"release","require_live_on":"staging","require_tests":true},
		{"name":"dev","deploy_command":"./d","trigger":"merge","require_tests":true},
		{"name":"new","deploy_command":"./n","source":"releases","trigger":"merge"}]`), &envs); err != nil {
		t.Fatal(err)
	}
	if envs[0].DeployCommand != MergeBuildCommand("make", "./s") {
		t.Errorf("build not merged on reading: %q", envs[0].DeployCommand)
	}
	if _, ok := envs[3].Legacy(); ok {
		t.Error("an environment with a source kept old settings")
	}
	clean, err := CleanEnvironments(envs)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		source, from     string
		pre, auto, tests bool
	}{{SourceReleases, "", false, true, false}, {SourcePromote, "staging", false, false, false}, {SourceMain, "", false, true, true}, {SourceReleases, "", false, false, false}}
	for i, w := range want {
		e := clean[i]
		if e.Source != w.source || e.PromoteFrom != w.from || e.IncludePrereleases != w.pre || e.AutoDeploy != w.auto || e.RequireTests != w.tests {
			t.Errorf("%s: %+v", e.Name, e)
		}
		if _, ok := e.Legacy(); ok {
			t.Errorf("%s: old settings kept after cleaning", e.Name)
		}
	}
	b, _ := json.Marshal(clean)
	for _, f := range []string{"trigger", "release_tags_only", "final_releases_only", "wait_for_build", "require_live_on", "build_command"} {
		if strings.Contains(string(b), `"`+f+`"`) {
			t.Errorf("%s written: %s", f, b)
		}
	}
	// The caller's environments are left as they were.
	if _, ok := envs[1].Legacy(); !ok {
		t.Error("CleanEnvironments changed its argument")
	}
}

// Settings history lists the new settings by name, and nothing for the old
// ones an environment was read with.
func TestDiffSourceSettings(t *testing.T) {
	before := []Environment{{Name: "production", DeployCommand: "x"}}
	// Set the old settings directly: UnmarshalJSON drops them when the JSON
	// has a source.
	e := Environment{Name: "production", DeployCommand: "x", Source: SourcePromote, PromoteFrom: "staging", AutoDeploy: true,
		legacy: &LegacyEnvSettings{Trigger: "merge"}}
	after := []Environment{e}
	ch := DiffEnvironments(before, after)
	if len(ch) != 1 {
		t.Fatalf("changes: %+v", ch)
	}
	var fields []string
	for _, f := range ch[0].Diff {
		fields = append(fields, f.Field+"="+f.To)
	}
	if strings.Join(fields, " ") != "source=promote promote_from=staging auto_deploy=true" {
		t.Errorf("diff: %v", fields)
	}
}
