package model

// DraftGroup is drafts Group & combine proposes to combine into one task:
// a short name for what they have in common, and their ids, the one to
// keep (the most severe) first.
type DraftGroup struct {
	Name string   `json:"name"`
	IDs  []string `json:"ids"`
}

// GroupProposal is how Group & combine proposes to sort drafts: Groups of
// two or more related drafts, and Alone, the drafts that fit in none. It
// changes nothing; combining each group is a separate step.
type GroupProposal struct {
	Groups []DraftGroup `json:"groups"`
	Alone  []string     `json:"alone"`
	// By is what sorted them: "claude", or "rules" (the heuristic, when
	// Claude isn't available or its answer wasn't usable).
	By string `json:"by"`
}

// Who made a GroupProposal.
const (
	GroupedByClaude = "claude"
	GroupedByRules  = "rules"
)
