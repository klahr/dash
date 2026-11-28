package store

import "slices"

// closesCycle reports the first of deps that depends, by way of others, on
// id, which would make a cycle if id came to depend on deps. next gives what
// a node depends on.
func closesCycle(id string, deps []string, next func(string) []string) (string, bool) {
	seen := map[string]bool{}
	var reaches func(from string) bool // whether from depends on id
	reaches = func(from string) bool {
		if from == id {
			return true
		}
		if seen[from] {
			return false
		}
		seen[from] = true
		return slices.ContainsFunc(next(from), reaches)
	}
	for _, d := range deps {
		if reaches(d) {
			return d, true
		}
	}
	return "", false
}
