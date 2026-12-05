package gitops

import (
	"context"
	"slices"
	"testing"
)

// A -z path list keeps a path's leading space, even on the first path, which
// trimming the whole output would remove.
func TestChangedKeepsLeadingSpace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	g, _, wt := liveRepo(t)

	base, err := g.Snapshot(ctx, "p", wt, "", "base")
	if err != nil {
		t.Fatal(err)
	}
	writeIn(t, wt, " x.css", "p {}\n") // sorts before every other path
	writeIn(t, wt, "a.css", "button { color: green; }\n")
	cur, err := g.Snapshot(ctx, "p", wt, "", "cur")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{" x.css", "a.css"}
	files, err := g.ChangedBetween(ctx, "p", wt, base, cur)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(files, want) {
		t.Errorf("ChangedBetween = %q, want %q", files, want)
	}
	since, err := g.ChangedSince(ctx, "p", wt, base)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(since, want) {
		t.Errorf("ChangedSince = %q, want %q", since, want)
	}
}
