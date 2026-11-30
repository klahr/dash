package api

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/klahr/dash/internal/model"
)

// Picking a runner for a draft nobody owns yet (Dash made it) makes the
// picker its owner (RunBy), so their own runner takes it. A draft another
// member owns stays refused on the picker's runner, and the refusal names
// whose task it is. The picker's own draft, and a shared runner for anyone's,
// are accepted.
func TestRunOnOwnerOfTheTask(t *testing.T) {
	parallel(t)
	f := newFleetServer(t)
	if _, err := raw(f.s).UpdateProject(f.web.ID, func(x *model.Project) error { x.RunsOn = []string{model.LabelAny}; return nil }); err != nil {
		t.Fatal(err)
	}
	owner := func(name string) int64 {
		r, ok := f.rh.Get(f.ids[name])
		if !ok || r.OwnerID() == 0 {
			t.Fatalf("runner %s has no owner", name)
		}
		return r.OwnerID()
	}
	u, c := owner("u-box"), owner("c-box")
	draft := func(createdBy int64) model.Todo {
		td, err := raw(f.s).CreateTodo(model.Todo{ProjectID: f.web.ID, Title: "t", Prompt: "p", CreatedBy: createdBy})
		if err != nil {
			t.Fatal(err)
		}
		return td
	}
	pick := func(td model.Todo, runner string) (int, string, model.Todo) {
		w := send(f.c, "PATCH", "/api/todos/"+td.ID, `{"run_on":"`+f.ids[runner]+`"}`)
		got, err := raw(f.s).GetTodo(td.ID)
		if err != nil {
			t.Fatal(err)
		}
		return w.Code, w.Body.String(), got
	}

	// Dash's own draft: c picks their runner and becomes its owner.
	dash := draft(0)
	if code, body, got := pick(dash, "c-box"); code != http.StatusOK || got.RunOn != f.ids["c-box"] || got.RunBy != c ||
		!slices.Equal(got.WorkFor(), []int64{c}) {
		t.Errorf("ownerless draft on the picker's runner: %d %s, run_by %d run_on %q", code, body, got.RunBy, got.RunOn)
	}
	// Its owner is c now: u's runner still refuses it, naming c's task as theirs.
	if code, body, _ := pick(dash, "u-box"); code != http.StatusBadRequest || !strings.Contains(body, "this task is yours. Pick one of your runners or a shared one.") {
		t.Errorf("adopted draft on another member's runner: %d %s", code, body)
	}

	// Another member's draft: refused on c's runner, and the message names u.
	theirs := draft(u)
	code, body, got := pick(theirs, "c-box")
	if code != http.StatusBadRequest || got.RunBy != 0 || got.RunOn != "" ||
		!strings.Contains(body, "c-box is c's runner and only takes c's tasks; this task is u's. Pick one of u's runners or a shared one.") {
		t.Errorf("another member's draft: %d %s, run_by %d run_on %q", code, body, got.RunBy, got.RunOn)
	}
	if strings.Contains(body, "user 0") || strings.Contains(body, "is 's") {
		t.Errorf("message names no one: %s", body)
	}

	// The picker's own draft.
	if code, body, got := pick(draft(c), "c-box"); code != http.StatusOK || got.RunOn != f.ids["c-box"] || got.RunBy != 0 {
		t.Errorf("own draft on own runner: %d %s, run_by %d", code, body, got.RunBy)
	}

	// A shared runner takes anyone's: u's, and Dash's own (which becomes c's).
	reportAuth(t, f, "u-box", keySignIn)
	if err := f.rh.SetShared(f.ids["u-box"], true); err != nil {
		t.Fatal(err)
	}
	if code, body, got := pick(theirs, "u-box"); code != http.StatusOK || got.RunOn != f.ids["u-box"] {
		t.Errorf("another member's draft on a shared runner: %d %s", code, body)
	}
	if code, body, got := pick(draft(0), "u-box"); code != http.StatusOK || got.RunOn != f.ids["u-box"] || got.RunBy != c {
		t.Errorf("ownerless draft on a shared runner: %d %s, run_by %d", code, body, got.RunBy)
	}
}

// whoseTask never names user 0 or an empty name.
func TestWhoseTask(t *testing.T) {
	parallel(t)
	f := newFleetServer(t)
	sv := f.s.as(Caller{User: 424242, Org: 1})
	for _, users := range [][]int64{{0}, {model.DeletedUser}, {999999}, {424242}, {999999, 424242}} {
		got := sv.whoseTask(users)
		if got == "" || strings.Contains(got, "user 0") || strings.Contains(got, " 's") || strings.HasPrefix(got, "'s") {
			t.Errorf("whoseTask(%v) = %q", users, got)
		}
	}
	if got := sv.whoseTask([]int64{0}); !strings.Contains(got, "no one's") {
		t.Errorf("ownerless: %q", got)
	}
}
