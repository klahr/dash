package model

import (
	"encoding/json"
	"fmt"
	"strings"
)

// An environment's source: where what deploys to it comes from. Releases go
// one way, commit → release → environments in a row:
//
//   - SourceMain: each merge to the default branch, or any commit picked by
//     hand.
//   - SourceReleases: release tags only (pre-releases too with
//     IncludePrereleases). A release deploy always waits for its release
//     build to pass (DeployWaitingBuild); "Deploy anyway" is an admin's
//     override.
//   - SourcePromote: only what is live on PromoteFrom. The promote chain is
//     these settings, nothing else (not the environments' order).
//
// AutoDeploy says whether a new candidate deploys on its own. Every
// combination is valid; only a promote chain that names an environment the
// project hasn't, or goes round in a circle, is refused (checkSources).

// Environment.Source.
const (
	SourceMain     = "main"
	SourceReleases = "releases"
	SourcePromote  = "promote"
)

// SourceKind is e's source, SourceMain when it names none.
func (e Environment) SourceKind() string {
	if e.Source == "" {
		return SourceMain
	}
	return e.Source
}

// TakesReleasesOnly reports whether a deploy to e must be of a commit with a
// release tag (in the project's tag format), whatever asks for it, a
// rollback too.
func (e Environment) TakesReleasesOnly() bool { return e.SourceKind() == SourceReleases }

// PromotesFrom is the environment e takes what is live on ("" unless its
// source is SourcePromote).
func (e Environment) PromotesFrom() string {
	if e.SourceKind() != SourcePromote {
		return ""
	}
	return e.PromoteFrom
}

// NeedsTests reports whether a deploy to e needs the project's tests to
// have passed on its commit (RequireTests, with SourceMain only).
func (e Environment) NeedsTests() bool { return e.RequireTests && e.SourceKind() == SourceMain }

// DeploysOnMerge reports whether e deploys each merge to the default
// branch on its own.
func (e Environment) DeploysOnMerge() bool { return e.AutoDeploy && e.SourceKind() == SourceMain }

// DeploysRelease reports whether a release tag, pre a pre-release or not,
// deploys to e on its own (once its release build passed).
func (e Environment) DeploysRelease(pre bool) bool {
	return e.AutoDeploy && e.SourceKind() == SourceReleases && (!pre || e.IncludePrereleases)
}

// DeploysOnPromote reports whether a deploy going live on environment from
// deploys to e on its own.
func (e Environment) DeploysOnPromote(from string) bool {
	return e.AutoDeploy && from != "" && e.PromotesFrom() == from
}

// cleanSource checks e's source and puts it in its stored form: the
// settings that don't apply to it cleared.
func (e *Environment) cleanSource() error {
	e.Source = strings.ToLower(strings.TrimSpace(e.Source))
	e.PromoteFrom = strings.ToLower(strings.TrimSpace(e.PromoteFrom))
	switch e.Source {
	case "", SourceMain:
		e.Source = SourceMain
	case SourceReleases, SourcePromote:
	default:
		return fmt.Errorf("the source must be %s, %s or %s", SourceMain, SourceReleases, SourcePromote)
	}
	if e.Source != SourcePromote {
		e.PromoteFrom = ""
	}
	if e.Source != SourceReleases {
		e.IncludePrereleases = false
	}
	if e.Source != SourceMain {
		e.RequireTests = false
	}
	return nil
}

// checkSources refuses a promote chain that can't work: an environment
// that promotes from none, from itself, from one the project hasn't, or
// round a circle (a → b → a). envs are cleaned.
func checkSources(envs []Environment) error {
	byName := map[string]Environment{}
	for _, e := range envs {
		byName[e.Name] = e
	}
	for _, e := range envs {
		if e.SourceKind() != SourcePromote {
			continue
		}
		switch _, ok := byName[e.PromoteFrom]; {
		case e.PromoteFrom == "":
			return fmt.Errorf("environment %s: name the environment it promotes from", e.Name)
		case e.PromoteFrom == e.Name:
			return fmt.Errorf("environment %s: it can't promote from itself", e.Name)
		case !ok:
			return fmt.Errorf("environment %s: it promotes from %s, which the project has no environment named", e.Name, e.PromoteFrom)
		}
		chain := []string{e.Name}
		for cur := byName[e.PromoteFrom]; ; cur = byName[cur.PromoteFrom] {
			chain = append(chain, cur.Name)
			if cur.Name == e.Name {
				return fmt.Errorf("environment %s: the promote chain goes round in a circle (%s): one of them must take main or releases",
					e.Name, strings.Join(reversed(chain), " → "))
			}
			if cur.SourceKind() != SourcePromote || len(chain) > len(envs) {
				break
			}
		}
	}
	return nil
}

func reversed(s []string) []string {
	out := make([]string, len(s))
	for i, v := range s {
		out[len(s)-1-i] = v
	}
	return out
}

// ---- the settings Source replaced ----

// LegacyEnvSettings are an environment's settings from before Source (see
// the 0054 migration): what deployed on its own (Trigger: "manual",
// "merge" or "release"), and what a deploy needed. They are read, for one
// release, from an older client or hub, and mapped onto Source
// (UpgradeLegacy); they are never written.
type LegacyEnvSettings struct {
	Trigger           string `json:"trigger,omitempty"`
	ReleaseTagsOnly   bool   `json:"release_tags_only,omitempty"`
	FinalReleasesOnly bool   `json:"final_releases_only,omitempty"`
	WaitForBuild      bool   `json:"wait_for_build,omitempty"`
	RequireLiveOn     string `json:"require_live_on,omitempty"`
	BuildCommand      string `json:"build_command,omitempty"`
}

// any reports whether l sets anything Source stands for now.
func (l LegacyEnvSettings) any() bool {
	return strings.TrimSpace(l.Trigger) != "" || l.ReleaseTagsOnly || l.FinalReleasesOnly || l.WaitForBuild || strings.TrimSpace(l.RequireLiveOn) != ""
}

// trigger is l's trigger in its stored form ("manual" for none).
func (l LegacyEnvSettings) trigger() string {
	if t := strings.ToLower(strings.TrimSpace(l.Trigger)); t != "" {
		return t
	}
	return legacyManual
}

// Legacy is the old settings e was read with, if any.
func (e Environment) Legacy() (LegacyEnvSettings, bool) {
	if e.legacy == nil {
		return LegacyEnvSettings{}, false
	}
	return *e.legacy, true
}

// WithLegacy is e with old settings l, to map with UpgradeLegacy (tests,
// and the migration's own check).
func (e Environment) WithLegacy(l LegacyEnvSettings) Environment {
	e.legacy = &l
	return e
}

// UnmarshalJSON reads an environment, old settings included: a build
// command goes into the deploy command at once (MergeBuildCommand), the
// rest is kept for UpgradeLegacy unless the JSON has a source.
func (e *Environment) UnmarshalJSON(b []byte) error {
	type plain Environment
	var x struct {
		plain
		LegacyEnvSettings
	}
	if err := json.Unmarshal(b, &x); err != nil {
		return err
	}
	*e = Environment(x.plain)
	e.legacy = nil
	if x.BuildCommand != "" {
		e.DeployCommand = MergeBuildCommand(x.BuildCommand, e.DeployCommand)
	}
	if e.Source == "" && x.LegacyEnvSettings.any() {
		l := x.LegacyEnvSettings
		l.BuildCommand = ""
		e.legacy = &l
	}
	return nil
}

// MergeBuildCommand is the deploy script an environment with a build
// command gets now that it has none: the build first, in a subshell of its
// own (as when it ran apart: it can't change the deploy's shell, and its
// exit code stops the deploy), skipped when Dash hands over an artifact
// built already in DASH_ARTIFACT (a promotion, or a rollback), so
// promoting deploys what was built for the environment it comes from, as
// before. The 0054 migration writes exactly this (TestBuildMergeMigration).
func MergeBuildCommand(build, deploy string) string {
	build = CleanScript(build)
	if build == "" {
		return deploy
	}
	return "# Build (this was the environment's build command): skipped when DASH_ARTIFACT hands over a built artifact\n" +
		"if [ -z \"${DASH_ARTIFACT:-}\" ]; then\n(\n" + build + "\n) || exit $?\nfi\n" + deploy
}

// Kinds of EnvUpgradeNote: what mapping an environment's old settings onto
// Source changed, or found.
const (
	// NoteNeverDeployed: its old settings kept what it deployed on its own
	// from ever deploying (a merge needing a release tag, or a commit live
	// elsewhere first; a release tag needing to be live first on an
	// environment that deployed it at the same moment). It deploys nothing
	// on its own now either, until someone turns Deploys on its own on.
	NoteNeverDeployed = "never_deployed"
	// NoteNoLongerAutomatic: it deployed release tags on its own once they
	// were live on another environment; it promotes from that one now, by
	// hand, until someone turns Deploys on its own on (then everything
	// going live there promotes, not only release tags).
	NoteNoLongerAutomatic = "no_longer_automatic"
	// NoteTestsDropped: it needed passing tests, and its source isn't main
	// now: its release build, or the environment it promotes from, stands
	// for them.
	NoteTestsDropped = "tests_dropped"
)

// EnvUpgradeNote is one thing the move to Source changed, of one
// environment, for the people who run it to know.
type EnvUpgradeNote struct {
	Environment string `json:"environment"`
	Kind        string `json:"kind"`
}

// UpgradeLegacy maps the old settings of each of envs (a project's) read
// with them (UnmarshalJSON) onto Source and AutoDeploy, as the 0054
// migration does, and returns what changed that its people should know:
//
//   - Live on first X: source promote from X, not on its own (what goes live
//     on X is a wider set than the release tags it may have taken).
//   - On each release tag, or release tags only: source releases, pre-releases
//     included unless it took final releases only; on its own with the
//     release trigger.
//   - Else: source main, on its own with the merge trigger.
//
// Waiting for the release build goes: every release deploy waits now.
func UpgradeLegacy(envs []Environment) []EnvUpgradeNote {
	old := map[string]LegacyEnvSettings{}
	for _, e := range envs {
		if e.legacy != nil {
			old[strings.ToLower(strings.TrimSpace(e.Name))] = *e.legacy
		}
	}
	var notes []EnvUpgradeNote
	for i := range envs {
		e := &envs[i]
		if e.legacy == nil {
			continue
		}
		l := *e.legacy
		e.legacy = nil
		if e.Source != "" {
			continue
		}
		note := func(kind string) { notes = append(notes, EnvUpgradeNote{Environment: e.Name, Kind: kind}) }
		t, liveOn := l.trigger(), strings.ToLower(strings.TrimSpace(l.RequireLiveOn))
		switch {
		case liveOn != "":
			e.Source, e.PromoteFrom, e.AutoDeploy = SourcePromote, liveOn, false
			src := old[liveOn]
			switch {
			case t == legacyMerge:
				note(NoteNeverDeployed)
			case t == legacyRelease && src.trigger() == legacyRelease && !(l.WaitForBuild && !src.WaitForBuild):
				note(NoteNeverDeployed)
			case t == legacyRelease:
				note(NoteNoLongerAutomatic)
			}
		case t == legacyRelease || l.ReleaseTagsOnly:
			e.Source, e.AutoDeploy = SourceReleases, t == legacyRelease
			e.IncludePrereleases = !(t == legacyRelease && l.FinalReleasesOnly)
			if t == legacyMerge {
				note(NoteNeverDeployed)
			}
		default:
			e.Source, e.AutoDeploy = SourceMain, t == legacyMerge
		}
		if e.RequireTests && e.Source != SourceMain {
			e.RequireTests = false
			note(NoteTestsDropped)
		}
	}
	return notes
}

// The old Trigger values (LegacyEnvSettings.Trigger).
const (
	legacyManual  = "manual"
	legacyMerge   = "merge"
	legacyRelease = "release"
)
