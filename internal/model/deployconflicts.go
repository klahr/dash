package model

import (
	"fmt"
	"strings"
)

// Trigger conflicts: settings of an environment that each make sense alone
// but together keep its own trigger (Environment.Trigger) from ever
// deploying. Saving them is allowed; the settings and the environment's card
// on the Deploys page say what won't happen, both from TriggerConflicts.

// TriggerConflict is one such combination.
type TriggerConflict struct {
	// Field is the setting the warning goes beside, by its JSON name
	// ("release_tags_only", "require_live_on").
	Field string `json:"field"`
	// Message says what won't happen, and how to fix it.
	Message string `json:"message"`
}

// TriggerConflicts is what keeps envs[i]'s trigger from deploying, given
// the project's other environments envs (as saved, or as being edited):
//
//   - On each merge, with release tags only: a merge's commit has no
//     release tag, so its deploy never starts (DeploysOnMerge).
//   - On each merge, with Live on first: a merged commit is new, so it
//     was never live on the other environment, and its deploy is refused.
//   - On each release tag, with Live on first naming an environment that
//     also deploys each release tag: both are asked for at the same moment
//     (or both once the release build passed), so the tag's commit isn't
//     live there yet, and the deploy here is refused.
func TriggerConflicts(envs []Environment, i int) []TriggerConflict {
	if i < 0 || i >= len(envs) {
		return nil
	}
	e := envs[i]
	trigger := strings.ToLower(strings.TrimSpace(e.Trigger))
	liveOn := strings.ToLower(strings.TrimSpace(e.RequireLiveOn))
	var out []TriggerConflict
	switch trigger {
	case EnvTriggerMerge:
		if e.ReleaseTagsOnly {
			out = append(out, TriggerConflict{Field: "release_tags_only", Message: "Merges deploy nothing here: " +
				"“Deploys: release tags only” refuses a merged commit, which has no release tag. " +
				"Untick it to deploy each merge, or set “Deploys on its own” to “On each release tag”."})
			break // the merge's deploy doesn't even start: Live on first doesn't matter
		}
		if liveOn != "" {
			out = append(out, TriggerConflict{Field: "require_live_on", Message: fmt.Sprintf("Merges deploy nothing here: "+
				"a merged commit is new, so it was never live on %s, and “Live on first” refuses it. "+
				"Set “Deploys on its own” to “No” and promote from %s, or clear “Live on first”.", liveOn, liveOn)})
		}
	case EnvTriggerRelease:
		if liveOn == "" {
			break
		}
		for _, src := range envs {
			if !strings.EqualFold(strings.TrimSpace(src.Name), liveOn) || strings.ToLower(strings.TrimSpace(src.Trigger)) != EnvTriggerRelease {
				continue
			}
			// Waiting for the release build here while the other doesn't
			// gives it time to go live first: no conflict.
			if e.WaitForBuild && !src.WaitForBuild {
				break
			}
			out = append(out, TriggerConflict{Field: "require_live_on", Message: fmt.Sprintf("Release tags don't deploy here: "+
				"%s deploys each release tag at the same moment, so a new tag's commit isn't live on %s yet, and “Live on first” refuses it. "+
				"Set %s to deploy each merge, or clear “Live on first”.", liveOn, liveOn, liveOn)})
			break
		}
	}
	return out
}
