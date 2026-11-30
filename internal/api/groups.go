package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/klahr/dash/internal/agent"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/store"
)

// Group & combine: Dash sorts many drafts into groups of related ones
// (agent.Titler.Group on the caller's runner, or agent.HeuristicGroups),
// the user checks the groups, and each group is combined into one task
// (combineTodos). Proposing changes nothing.

// grouper is a SmallClaude that groups drafts (agent.Titler does).
type grouper interface {
	Group(ctx context.Context, input string) (string, error)
}

// proposeGroupsReq is POST /api/projects/{pid}/todos/group's body.
type proposeGroupsReq struct {
	IDs []string `json:"ids"`
}

// proposeGroups handles POST /api/projects/{pid}/todos/group {"ids": [...]}:
// how to group those drafts (model.GroupProposal). Nothing changes.
func (s *Server) proposeGroups(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	var req proposeGroupsReq
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	out, err := sv.proposeGroups(r.Context(), r.PathValue("pid"), req.IDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// proposeGroups proposes how to group drafts ids of project pid: Claude's
// groups, or the heuristic's when Claude can't be asked or its answer isn't
// usable.
func (sv *service) proposeGroups(ctx context.Context, pid string, ids []string) (model.GroupProposal, error) {
	drafts, err := sv.groupDrafts(pid, ids)
	if err != nil {
		return model.GroupProposal{}, err
	}
	reply, err := sv.askGroups(ctx, agent.GroupInput(drafts))
	if err == nil {
		var p model.GroupProposal
		if p, err = agent.ParseGroups(reply, drafts); err == nil {
			return p, nil
		}
	}
	slog.Debug("group drafts: by rules", "err", err)
	return agent.HeuristicGroups(drafts), nil
}

// groupDrafts is what grouping reads of drafts ids, once checked that
// there are two or more, all drafts of project pid.
func (sv *service) groupDrafts(pid string, ids []string) ([]agent.GroupDraft, error) {
	ids = uniqueIDs(ids)
	if len(ids) < 2 {
		return nil, fmt.Errorf("%w: choose at least two drafts", store.ErrBadMerge)
	}
	if len(ids) > agent.MaxGroupDrafts {
		return nil, fmt.Errorf("%w: choose at most %d drafts", errBadRequest, agent.MaxGroupDrafts)
	}
	out := make([]agent.GroupDraft, 0, len(ids))
	for _, id := range ids {
		t, err := sv.data.GetTodo(id)
		if err != nil || t.ProjectID != pid {
			return nil, fmt.Errorf("task %q: %w", id, store.ErrNotFound)
		}
		if t.Status != model.StatusDraft {
			return nil, fmt.Errorf("%w: %q is %s; only drafts can be combined", store.ErrBadMerge, t.Title, t.Status)
		}
		out = append(out, agent.GroupDraftOf(t))
	}
	return out, nil
}

// askGroups asks Claude to group drafts (input: agent.GroupInput's), here or
// on the caller's runner.
func (sv *service) askGroups(ctx context.Context, input string) (string, error) {
	if sv.s.hub() {
		return sv.smallCall(ctx, "group", input)
	}
	g, ok := sv.s.Small.(grouper)
	if !ok {
		return "", errNoGrouper
	}
	return g.Group(ctx, input)
}

var errNoGrouper = errors.New("grouping drafts with Claude is not available")

// combineGroupsReq is POST /api/projects/{pid}/todos/combine-groups's body.
type combineGroupsReq struct {
	Groups []model.DraftGroup `json:"groups"`
}

// CombinedGroups is what combining groups of drafts did: the tasks the
// groups became, in order, and how many drafts went into them.
type CombinedGroups struct {
	Tasks  []model.Todo `json:"tasks"`
	Drafts int          `json:"drafts"`
}

// combineGroups handles POST /api/projects/{pid}/todos/combine-groups
// {"groups": [{"name", "ids"}, ...]}: each group's drafts are combined
// into one task, the most severe kept (CombinedGroups).
func (s *Server) combineGroups(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.service(w, r)
	if !ok {
		return
	}
	var req combineGroupsReq
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	out, err := sv.combineGroups(r.PathValue("pid"), req.Groups)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// combineGroups combines each group of drafts of project pid into one
// task: the most severe of its drafts, which gets the others (combineTodos).
// Every group is checked before any is combined: two or more drafts of
// pid each, no draft in two groups. Should combining one fail all the same
// (a draft queued meanwhile), the groups before it stay combined and the
// error says how far it got.
func (sv *service) combineGroups(pid string, groups []model.DraftGroup) (CombinedGroups, error) {
	out := CombinedGroups{Tasks: []model.Todo{}}
	if len(groups) == 0 {
		return out, fmt.Errorf("%w: no groups to combine", store.ErrBadMerge)
	}
	seen := map[string]bool{}
	sorted := make([][]string, len(groups))
	for n, g := range groups {
		ids := uniqueIDs(g.IDs)
		drafts, err := sv.groupDrafts(pid, ids)
		if err != nil {
			return out, groupErr(g, n, err)
		}
		for _, id := range ids {
			if seen[id] {
				return out, groupErr(g, n, fmt.Errorf("%w: a draft is in two groups", store.ErrBadMerge))
			}
			seen[id] = true
		}
		slices.SortStableFunc(drafts, func(a, b agent.GroupDraft) int { return cmp.Compare(a.Severity.Rank(), b.Severity.Rank()) })
		for _, d := range drafts {
			sorted[n] = append(sorted[n], d.ID)
		}
	}
	for n, ids := range sorted {
		t, err := sv.combineTodos(pid, ids)
		if err != nil {
			if n > 0 {
				err = fmt.Errorf("%w (%d of %d groups were combined)", err, n, len(sorted))
			}
			return out, groupErr(groups[n], n, err)
		}
		out.Tasks = append(out.Tasks, t)
		out.Drafts += len(ids)
	}
	return out, nil
}

// groupErr says which group err is about.
func groupErr(g model.DraftGroup, n int, err error) error {
	name := strings.TrimSpace(g.Name)
	if name == "" {
		name = fmt.Sprintf("group %d", n+1)
	}
	return fmt.Errorf("%s: %w", name, err)
}

// uniqueIDs is ids trimmed, without blanks, each once, in order.
func uniqueIDs(ids []string) []string {
	var out []string
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}
