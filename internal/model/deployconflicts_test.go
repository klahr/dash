package model

import (
	"strings"
	"testing"
)

func TestTriggerConflicts(t *testing.T) {
	staging := Environment{Name: "staging", Trigger: EnvTriggerMerge}
	stagingOnRelease := Environment{Name: "staging", Trigger: EnvTriggerRelease}
	cases := []struct {
		name  string
		envs  []Environment // the last one is checked
		field string        // "": no conflict
		says  string
	}{
		{"manual, release tags only", []Environment{{Name: "production", Trigger: EnvTriggerManual, ReleaseTagsOnly: true}}, "", ""},
		{"default trigger", []Environment{{Name: "production", ReleaseTagsOnly: true, RequireLiveOn: "staging"}}, "", ""},
		{"merge alone", []Environment{{Name: "production", Trigger: EnvTriggerMerge}}, "", ""},
		{"merge, release tags only", []Environment{{Name: "production", Trigger: EnvTriggerMerge, ReleaseTagsOnly: true}}, "release_tags_only", "Merges deploy nothing"},
		{"merge, release tags only and live on first: one warning", []Environment{staging, {Name: "production", Trigger: EnvTriggerMerge, ReleaseTagsOnly: true, RequireLiveOn: "staging"}}, "release_tags_only", "release tags only"},
		{"merge, live on first", []Environment{staging, {Name: "production", Trigger: "merge", RequireLiveOn: "staging"}}, "require_live_on", "never live on staging"},
		{"as typed in the settings", []Environment{staging, {Name: "production", Trigger: " Merge ", RequireLiveOn: "Staging"}}, "require_live_on", "never live on staging"},
		{"release, release tags only", []Environment{{Name: "production", Trigger: EnvTriggerRelease, ReleaseTagsOnly: true}}, "", ""},
		{"release, live on an environment that deploys merges", []Environment{staging, {Name: "production", Trigger: EnvTriggerRelease, RequireLiveOn: "staging"}}, "", ""},
		{"release, live on a manual environment", []Environment{{Name: "staging"}, {Name: "production", Trigger: EnvTriggerRelease, RequireLiveOn: "staging"}}, "", ""},
		{"release, live on an environment that deploys release tags too", []Environment{stagingOnRelease, {Name: "production", Trigger: EnvTriggerRelease, RequireLiveOn: "staging"}}, "require_live_on", "at the same moment"},
		{"both wait for the build", []Environment{{Name: "staging", Trigger: EnvTriggerRelease, WaitForBuild: true}, {Name: "production", Trigger: EnvTriggerRelease, WaitForBuild: true, RequireLiveOn: "staging"}}, "require_live_on", "at the same moment"},
		{"only this one waits for the build", []Environment{stagingOnRelease, {Name: "production", Trigger: EnvTriggerRelease, WaitForBuild: true, RequireLiveOn: "staging"}}, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := TriggerConflicts(c.envs, len(c.envs)-1)
			if c.field == "" {
				if len(got) != 0 {
					t.Fatalf("got %+v, want no conflict", got)
				}
				return
			}
			if len(got) != 1 || got[0].Field != c.field || !strings.Contains(got[0].Message, c.says) {
				t.Fatalf("got %+v, want one on %s saying %q", got, c.field, c.says)
			}
		})
	}
	if got := TriggerConflicts(nil, 0); got != nil {
		t.Errorf("out of range: got %+v", got)
	}
}
