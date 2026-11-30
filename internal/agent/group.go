package agent

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/textutil"
)

// Group & combine: many drafts (often a scan's findings) sorted into a few
// groups of related ones, each to be combined into one task. Claude
// proposes the groups in one short call (Titler.Group, JSON out, read by
// ParseGroups); HeuristicGroups sorts them by rules when it can't. Nothing
// is combined here: the user checks the groups first.

// GroupDraft is what grouping reads of one draft: Group sends ID, Title,
// Tags and Issues; the heuristic also uses Source and Severity.
type GroupDraft struct {
	ID       string         `json:"id"`
	Title    string         `json:"title"`
	Tags     []string       `json:"tags,omitempty"`
	Issues   []GroupIssue   `json:"issues,omitempty"`
	Source   string         `json:"-"` // who reported its first issue ("scan:security"); "" for a plain draft
	Severity model.Severity `json:"-"` // its issues' worst; "" for none
}

// GroupIssue is where one of a draft's issues is and what found it.
type GroupIssue struct {
	File string `json:"file,omitempty"`
	Rule string `json:"rule,omitempty"`
}

// maxGroupIssues is how many of a draft's issues Group sends.
const maxGroupIssues = 8

// MaxGroupDrafts is how many drafts can be grouped at once.
const MaxGroupDrafts = 200

// maxGroupInput is how long Group's input may be, in bytes.
const maxGroupInput = 80000

// GroupDraftOf is what grouping reads of draft t.
func GroupDraftOf(t model.Todo) GroupDraft {
	d := GroupDraft{ID: t.ID, Title: textutil.ClipNote(strings.TrimSpace(t.Title), 160, "…"), Tags: t.Tags}
	if t.Finding == nil {
		return d
	}
	d.Severity = t.Finding.Severity()
	for n, is := range t.Finding.Issues {
		if n == 0 {
			d.Source = is.Source
		}
		if len(d.Issues) < maxGroupIssues && (is.File != "" || is.Rule != "") {
			d.Issues = append(d.Issues, GroupIssue{File: is.File, Rule: is.Rule})
		}
	}
	return d
}

// GroupInput is Group's input for drafts: one JSON object per line.
func GroupInput(drafts []GroupDraft) string {
	var b strings.Builder
	for _, d := range drafts {
		line, _ := json.Marshal(d)
		b.Write(line)
		b.WriteByte('\n')
	}
	return b.String()
}

const groupSystem = "You sort a software project's draft tasks into groups to combine. Reply with only JSON."

const groupPrompt = "Below are draft tasks of one software project, one JSON object per line: id, title, tags, " +
	"and the files and rules of the problems each one fixes. They will be combined, one task per group, so a coding " +
	"agent fixes each group in one go and a reviewer reads one diff for it.\n\n" +
	"Put drafts in one group when they touch the same file or area of the code, or need the same kind of fix " +
	"(for example \"use the textutil helpers\", \"remove dead code\", \"settings sheets\", \"board and task pane\"). " +
	"Aim for groups of 2 to 6 drafts. A draft that fits in no group stays out of all of them: leave it out. " +
	"Use each id at most once, exactly as given; never invent ids.\n\n" +
	"Reply with only a JSON array, one object per group: " +
	`{"name": "...", "ids": ["...", "..."]}. ` +
	"name: what the group's drafts have in common, at most 6 words, sentence case.\n\nDrafts:\n"

// Group asks Claude how to group drafts (input: GroupInput's), and
// answers its reply, for ParseGroups to read.
func (t Titler) Group(ctx context.Context, input string) (string, error) {
	if strings.TrimSpace(input) == "" {
		return "", errors.New("no drafts to group")
	}
	if len(input) > maxGroupInput {
		return "", errors.New("too many drafts to group with Claude")
	}
	return t.run(ctx, PromptRequest{Model: t.Model, Timeout: 2 * time.Minute}, groupSystem, groupPrompt+input)
}

// ParseGroups reads Group's reply about drafts: a JSON array of groups,
// perhaps in a code fence or with words around it. It fails if the reply
// names an id that isn't one of the drafts', or a group without ids
// (an answer to another question). An id named again is kept in
// its first group only; a group left with fewer than two drafts is
// dropped, its draft alone. Each group's drafts are ordered most severe
// first (then as given), the groups by their first draft.
func ParseGroups(reply string, drafts []GroupDraft) (model.GroupProposal, error) {
	i, j := strings.IndexByte(reply, '['), strings.LastIndexByte(reply, ']')
	if i < 0 || j < i {
		return model.GroupProposal{}, errors.New("no groups were proposed")
	}
	var raw []struct {
		Name string   `json:"name"`
		IDs  []string `json:"ids"`
	}
	if err := json.Unmarshal([]byte(reply[i:j+1]), &raw); err != nil {
		return model.GroupProposal{}, fmt.Errorf("the proposed groups weren't readable: %w", err)
	}
	known := make(map[string]bool, len(drafts))
	for _, d := range drafts {
		known[d.ID] = true
	}
	used := map[string]bool{}
	var groups [][]string
	var names []string
	for _, g := range raw {
		if len(g.IDs) == 0 {
			return model.GroupProposal{}, errors.New("the proposed groups weren't readable: a group without ids")
		}
		var ids []string
		for _, id := range g.IDs {
			id = strings.TrimSpace(id)
			if !known[id] {
				return model.GroupProposal{}, fmt.Errorf("the proposed groups name a draft that wasn't asked about: %q", id)
			}
			if used[id] {
				continue
			}
			used[id] = true
			ids = append(ids, id)
		}
		if len(ids) < 2 {
			for _, id := range ids {
				used[id] = false
			}
			continue
		}
		groups = append(groups, ids)
		names = append(names, cleanGroupName(g.Name))
	}
	return proposal(drafts, groups, names, model.GroupedByClaude), nil
}

// cleanGroupName is a group's name as Claude wrote it, on one line, without
// quotes or Markdown; "" when it has none worth showing.
func cleanGroupName(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.Trim(s, "\"'`*#. ")
	return textutil.ClipNote(s, 60, "…")
}

// maxRuleGroup is how many drafts a group the heuristic makes has at most.
const maxRuleGroup = 6

// HeuristicGroups groups drafts without Claude: first those reported by
// the same source in the same directory (a file at the repository's root
// counts as its own), then, of the rest, those of the same source whose
// rules start alike ("dead-code/…"). Groups of more than six are split.
// A draft without a file or rule stays alone.
func HeuristicGroups(drafts []GroupDraft) model.GroupProposal {
	var groups [][]string
	var names []string
	taken := map[string]bool{}
	pass := func(key func(GroupDraft) (string, string)) {
		type bucket struct {
			name string
			ds   []GroupDraft
		}
		var order []string
		buckets := map[string]*bucket{}
		for _, d := range drafts {
			if taken[d.ID] {
				continue
			}
			k, name := key(d)
			if k == "" {
				continue
			}
			k = d.Source + "\x00" + k
			if buckets[k] == nil {
				buckets[k] = &bucket{name: name}
				order = append(order, k)
			}
			buckets[k].ds = append(buckets[k].ds, d)
		}
		for _, k := range order {
			b := buckets[k]
			if len(b.ds) < 2 {
				continue
			}
			// Drafts of one file stay together when the bucket is split.
			slices.SortStableFunc(b.ds, func(x, y GroupDraft) int { return cmp.Compare(firstFile(x), firstFile(y)) })
			parts := (len(b.ds) + maxRuleGroup - 1) / maxRuleGroup
			for p := range parts {
				chunk := b.ds[p*len(b.ds)/parts : (p+1)*len(b.ds)/parts]
				ids := make([]string, len(chunk))
				for n, d := range chunk {
					ids[n], taken[d.ID] = d.ID, true
				}
				name := b.name
				if parts > 1 {
					name = fmt.Sprintf("%s (%d of %d)", b.name, p+1, parts)
				}
				groups = append(groups, ids)
				names = append(names, name)
			}
		}
	}
	pass(func(d GroupDraft) (string, string) {
		f := firstFile(d)
		if f == "" {
			return "", ""
		}
		dir := path.Dir(f)
		if dir == "." {
			dir = f
		}
		return "dir:" + dir, dir
	})
	pass(func(d GroupDraft) (string, string) {
		p := rulePrefix(d)
		if p == "" {
			return "", ""
		}
		return "rule:" + p, p
	})
	return proposal(drafts, groups, names, model.GroupedByRules)
}

// firstFile is the first file d's issues name, with forward slashes.
func firstFile(d GroupDraft) string {
	for _, is := range d.Issues {
		f := strings.ReplaceAll(strings.TrimSpace(is.File), "\\", "/")
		if f == "" {
			continue
		}
		if f = path.Clean(f); f != "." && f != "/" {
			return f
		}
	}
	return ""
}

// rulePrefix is the start of the first rule d's issues name, up to a
// "/", ":" or ".", in lower case.
func rulePrefix(d GroupDraft) string {
	for _, is := range d.Issues {
		r := strings.ToLower(strings.TrimSpace(is.Rule))
		if i := strings.IndexAny(r, "/:."); i >= 0 {
			r = r[:i]
		}
		if r != "" {
			return r
		}
	}
	return ""
}

// proposal is groups (ids of drafts, each in one group at most) with
// their names: each group's drafts most severe first (then in drafts'
// order), the groups in the order of their first draft, and the drafts
// in no group, in drafts' order. A group without a name gets one.
func proposal(drafts []GroupDraft, groups [][]string, names []string, by string) model.GroupProposal {
	at := make(map[string]int, len(drafts))
	sev := make(map[string]int, len(drafts))
	for n, d := range drafts {
		at[d.ID], sev[d.ID] = n, d.Severity.Rank()
	}
	out := model.GroupProposal{Groups: []model.DraftGroup{}, Alone: []string{}, By: by}
	grouped := map[string]bool{}
	for n, ids := range groups {
		ids = slices.Clone(ids)
		slices.SortStableFunc(ids, func(a, b string) int { return cmp.Or(cmp.Compare(sev[a], sev[b]), cmp.Compare(at[a], at[b])) })
		for _, id := range ids {
			grouped[id] = true
		}
		out.Groups = append(out.Groups, model.DraftGroup{Name: names[n], IDs: ids})
	}
	slices.SortStableFunc(out.Groups, func(a, b model.DraftGroup) int {
		return cmp.Compare(slices.Min(indexes(a.IDs, at)), slices.Min(indexes(b.IDs, at)))
	})
	for n := range out.Groups {
		if out.Groups[n].Name == "" {
			out.Groups[n].Name = fmt.Sprintf("Group %d", n+1)
		}
	}
	for _, d := range drafts {
		if !grouped[d.ID] {
			out.Alone = append(out.Alone, d.ID)
		}
	}
	return out
}

func indexes(ids []string, at map[string]int) []int {
	out := make([]int, len(ids))
	for n, id := range ids {
		out[n] = at[id]
	}
	return out
}
