package model

import "strings"

// UniqueIDs is ids trimmed, without blanks, each once, in the order given.
// It is nil when none are left: a caller that must send [] rather than null
// checks for that.
func UniqueIDs(ids []string) []string {
	var out []string
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// uniqueIDsOrEmpty is UniqueIDs, but [] rather than nil.
func uniqueIDsOrEmpty(ids []string) []string {
	if out := UniqueIDs(ids); out != nil {
		return out
	}
	return []string{}
}
