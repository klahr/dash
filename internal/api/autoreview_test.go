package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/klahr/dash/internal/agent"
	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/model"
)

// reviewChat is a chat that sends deltas and then returns err, and keeps
// what it was asked: the directory, the history and whether ctx was
// read-only.
type reviewChat struct {
	deltas []agent.ChatDelta
	err    error

	mu       sync.Mutex
	calls    int
	dir      string
	history  []agent.ChatMessage
	readOnly bool
}

func (c *reviewChat) Stream(ctx context.Context, dir string, h []agent.ChatMessage, emit func(agent.ChatDelta)) error {
	c.mu.Lock()
	c.calls++
	c.dir, c.history, c.readOnly = dir, h, agent.IsReadOnly(ctx)
	c.mu.Unlock()
	for _, d := range c.deltas {
		emit(d)
	}
	return c.err
}

// autoReviewTask is a project with a task in review whose worktree has a
// commit changing feature.txt.
func autoReviewTask(t *testing.T) (*releaseRepo, model.Todo) {
	t.Helper()
	rr := newReleaseRepo(t, "")
	wt := filepath.Join(t.TempDir(), "wt")
	rgit(t, rr.repo, "worktree", "add", "-q", "-b", "dash/todo-1", wt, "main")
	writeRepoFile(t, wt, "feature.txt", "new feature\n")
	rgit(t, wt, "add", "-A")
	rgit(t, wt, "commit", "-q", "-m", "Claude's work")
	td, err := raw(rr.s).CreateTodo(model.Todo{ProjectID: rr.p.ID, Title: "Add feature", Prompt: "add it", Status: model.StatusReview,
		Worktree: &model.Worktree{Path: wt, Branch: "dash/todo-1", BaseBranch: "main"}})
	if err != nil {
		t.Fatal(err)
	}
	return rr, td
}

// The review asks Claude read-only, in the task's worktree, with the task
// and its diff; the question and the answer, with its usage, are added to
// the task's chat.
func TestAutoReviewAnswers(t *testing.T) {
	rr, td := autoReviewTask(t)
	usage := &model.ChatUsage{InputTokens: 12, OutputTokens: 34}
	chat := &reviewChat{deltas: []agent.ChatDelta{
		{Kind: "text", Text: "Looks good. "},
		{Kind: "text", Text: "Ready to merge"},
		{Kind: "usage", Usage: usage},
		{Kind: "done"},
	}}
	rr.s.Chat = chat
	got, err := rr.s.AutoReview(context.Background(), td, rr.p)
	if err != nil || got != "Looks good. Ready to merge" {
		t.Fatalf("AutoReview = %q, %v", got, err)
	}
	if !chat.readOnly {
		t.Error("the review ran with tools that may change files: nobody is there to approve them")
	}
	if chat.dir != td.Worktree.Path {
		t.Errorf("ran in %q, want the worktree %q", chat.dir, td.Worktree.Path)
	}
	asked := ""
	for _, m := range chat.history {
		asked += m.Content
	}
	for _, want := range []string{model.AutoReviewPrompt(rr.p), "Add feature", "feature.txt"} {
		if !strings.Contains(asked, want) {
			t.Errorf("Claude was not sent %q: %q", want, asked)
		}
	}
	msgs := raw(rr.s).TodoChat(td.ID)
	if len(msgs) < 2 {
		t.Fatalf("task chat %+v", msgs)
	}
	q, a := msgs[len(msgs)-2], msgs[len(msgs)-1]
	if q.Role != "user" || q.Content != model.AutoReviewPrompt(rr.p) || q.At == nil {
		t.Errorf("question %+v", q)
	}
	if a.Role != "assistant" || a.Content != got || a.At == nil || a.Usage == nil || *a.Usage != *usage {
		t.Errorf("answer %+v", a)
	}
}

// A streamed error fails the review even when Stream returns nil, so a
// partial reply is never read as a verdict; nothing is added to the chat.
func TestAutoReviewStreamedError(t *testing.T) {
	rr, td := autoReviewTask(t)
	rr.s.Chat = &reviewChat{deltas: []agent.ChatDelta{
		{Kind: "text", Text: "Ready to merge"},
		{Kind: "error", Text: "boom"},
	}}
	got, err := rr.s.AutoReview(context.Background(), td, rr.p)
	if err == nil || !strings.Contains(err.Error(), "boom") || got != "" {
		t.Fatalf("AutoReview = %q, %v; want the error boom and no answer", got, err)
	}
	if msgs := raw(rr.s).TodoChat(td.ID); len(msgs) != 0 {
		t.Errorf("a failed review was added to the chat: %+v", msgs)
	}

	// An error from Stream itself is returned too.
	rr.s.Chat = &reviewChat{deltas: []agent.ChatDelta{{Kind: "text", Text: "Ready to merge"}}, err: errors.New("claude exited")}
	if got, err := rr.s.AutoReview(context.Background(), td, rr.p); err == nil || !strings.Contains(err.Error(), "claude exited") || got != "" {
		t.Fatalf("AutoReview = %q, %v; want the Stream error", got, err)
	}
}

// An empty or whitespace-only reply is refused, not taken as an answer.
func TestAutoReviewEmpty(t *testing.T) {
	rr, td := autoReviewTask(t)
	rr.s.Chat = &reviewChat{deltas: []agent.ChatDelta{{Kind: "text", Text: " \n\t "}, {Kind: "done"}}}
	got, err := rr.s.AutoReview(context.Background(), td, rr.p)
	if err == nil || err.Error() != "the review came back empty" || got != "" {
		t.Fatalf("AutoReview = %q, %v", got, err)
	}
	if msgs := raw(rr.s).TodoChat(td.ID); len(msgs) != 0 {
		t.Errorf("an empty review was added to the chat: %+v", msgs)
	}
}

// Without a chat, or for a task with no worktree, there is nothing to ask.
func TestAutoReviewUnavailable(t *testing.T) {
	rr, td := autoReviewTask(t)
	rr.s.Chat = nil
	if _, err := rr.s.AutoReview(context.Background(), td, rr.p); !errors.Is(err, errChatUnavailable) {
		t.Errorf("no chat: %v, want errChatUnavailable", err)
	}

	chat := &reviewChat{deltas: []agent.ChatDelta{{Kind: "text", Text: "Ready to merge"}}}
	rr.s.Chat = chat
	td.Worktree = nil
	if got, err := rr.s.AutoReview(context.Background(), td, rr.p); err == nil || !strings.Contains(err.Error(), "no worktree") || got != "" {
		t.Errorf("no worktree: %q, %v", got, err)
	}
	if chat.calls != 0 {
		t.Error("Claude was asked to review a task with no worktree")
	}
}

// The tool calls of the review and the files it shows are saved with it in
// the task's chat; a shown file is stored as an upload of the task's org.
func TestAutoReviewKeepsToolsAndFiles(t *testing.T) {
	rr, td := autoReviewTask(t)
	rr.s.UploadRoot = t.TempDir()
	pdf := "%PDF-1.7\n%%EOF\n"
	rr.s.Chat = &reviewChat{deltas: []agent.ChatDelta{
		{Kind: "tool_use", ID: "t1", Tool: "Read", Input: json.RawMessage(`{"file_path":"feature.txt"}`)},
		{Kind: "tool_result", ID: "t1", Text: "new feature"},
		{Kind: "tool_use", ID: "t2", Tool: "mcp__dash_board__show_file", Input: json.RawMessage(`{"path":"report.pdf"}`)},
		{Kind: "tool_result", ID: "t2", Text: "shown", File: &mcptools.File{Name: "report.pdf", Type: "application/pdf", Data: []byte(pdf)}},
		{Kind: "text", Text: "Ready to merge"},
		{Kind: "done"},
	}}
	if got, err := rr.s.AutoReview(context.Background(), td, rr.p); err != nil || got != "Ready to merge" {
		t.Fatalf("AutoReview = %q, %v", got, err)
	}
	msgs := raw(rr.s).TodoChat(td.ID)
	if len(msgs) != 2 {
		t.Fatalf("task chat %+v", msgs)
	}
	a := msgs[1]
	if len(a.Tools) != 2 || a.Tools[0].ID != "t1" || a.Tools[0].Tool != "Read" || a.Tools[1].ID != "t2" {
		t.Errorf("saved tool calls %+v", a.Tools)
	}
	if len(a.Attachments) != 1 || a.Attachments[0].Name != "report.pdf" {
		t.Fatalf("saved attachments %+v", a.Attachments)
	}
	f := a.Attachments[0]
	w := send(rr.owner, "GET", "/api/uploads/"+f.ID+"/"+f.Name, "")
	if w.Code != http.StatusOK || w.Body.String() != pdf {
		t.Errorf("GET the upload in the task's org: %d %q", w.Code, w.Body)
	}
}

// A review of tool calls only, with no text, is refused as empty: it gives
// no verdict. Nothing is added to the chat.
func TestAutoReviewToolsOnly(t *testing.T) {
	rr, td := autoReviewTask(t)
	rr.s.Chat = &reviewChat{deltas: []agent.ChatDelta{
		{Kind: "tool_use", ID: "t1", Tool: "Read", Input: json.RawMessage(`{"file_path":"feature.txt"}`)},
		{Kind: "tool_result", ID: "t1", Text: "new feature"},
		{Kind: "done"},
	}}
	got, err := rr.s.AutoReview(context.Background(), td, rr.p)
	if err == nil || err.Error() != "the review came back empty" || got != "" {
		t.Fatalf("AutoReview = %q, %v", got, err)
	}
	if msgs := raw(rr.s).TodoChat(td.ID); len(msgs) != 0 {
		t.Errorf("a review of tool calls only was added to the chat: %+v", msgs)
	}
}
