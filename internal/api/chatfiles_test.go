package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/klahr/dash/internal/agent"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/store"
	"github.com/klahr/dash/internal/tunnel"
)

// promptChat answers like echoChat and keeps the last question it was given.
type promptChat struct {
	mu   sync.Mutex
	last agent.ChatMessage
	n    int
}

func (c *promptChat) Stream(_ context.Context, _ string, h []agent.ChatMessage, emit func(agent.ChatDelta)) error {
	c.mu.Lock()
	if len(h) > 0 {
		c.last = h[len(h)-1]
	}
	c.n++
	c.mu.Unlock()
	emit(agent.ChatDelta{Kind: "text", Text: "hi"})
	emit(agent.ChatDelta{Kind: "done"})
	return nil
}

func (c *promptChat) seen() (agent.ChatMessage, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last, c.n
}

// chatFilesFleet is a claudeFleet whose hub and runner keep uploads, and whose
// runner's chat keeps what it was asked.
func chatFilesFleet(t *testing.T) (*claudeFleet, *promptChat) {
	t.Helper()
	f := newClaudeFleet(t)
	f.hub.UploadRoot, f.runner.UploadRoot = t.TempDir(), t.TempDir()
	pc := &promptChat{}
	f.runner.Chat = pc
	return f, pc
}

// upload attaches a file on the hub as its owner.
func (f *claudeFleet) upload(t *testing.T, name, body string) model.Attachment {
	t.Helper()
	w := send(f.owner, "POST", "/api/uploads?name="+name, body)
	var a model.Attachment
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &a) != nil {
		t.Fatalf("upload %s: %d %s", name, w.Code, w.Body)
	}
	return a
}

// withFiles is a chatTurn's extra fields for messages, the last of which
// has atts.
func withFiles(extra map[string]any, msgs []agent.ChatMessage, atts ...model.Attachment) map[string]any {
	out := map[string]any{}
	for k, v := range extra {
		out[k] = v
	}
	msgs = append([]agent.ChatMessage(nil), msgs...)
	for _, a := range atts {
		msgs[len(msgs)-1].Attachments = append(msgs[len(msgs)-1].Attachments, model.Attachment{ID: a.ID})
	}
	out["messages"] = msgs
	return out
}

// runnerCopy is the runner's copy of hub upload a, if it has one.
func (f *claudeFleet) runnerCopy(t *testing.T, a model.Attachment) (string, bool) {
	t.Helper()
	path := filepath.Join(f.runner.UploadRoot, a.ID, a.Name)
	b, err := os.ReadFile(path)
	return string(b), err == nil
}

// A file attached to the general chat on a hub that doesn't run Claude is
// sent to the user's runner, which keeps it outside any checkout and names
// its own copy to Claude; a later turn sends it again only if the runner
// no longer has it.
func TestChatOnRunnerTakesAttachedFiles(t *testing.T) {
	parallel(t)

	f, pc := chatFilesFleet(t)
	a := f.upload(t, "spec.pdf", "%PDF-1.4 the spec")
	q := []agent.ChatMessage{{Role: "user", Content: "read this"}}
	kinds, texts := chatTurn(t, f.ownerWS, withFiles(nil, q, a))
	if kinds[len(kinds)-1] != "done" {
		t.Fatalf("chat with a file: %v %q", kinds, texts)
	}
	got, ok := f.runnerCopy(t, a)
	if !ok || got != "%PDF-1.4 the spec" {
		t.Fatalf("the runner's copy: %q %v", got, ok)
	}
	last, _ := pc.seen()
	local := filepath.Join(f.runner.UploadRoot, a.ID, a.Name)
	if !strings.Contains(last.Content, local) || strings.Contains(last.Content, f.hub.UploadRoot) {
		t.Errorf("Claude on the runner wasn't given its own copy %s: %q", local, last.Content)
	}
	if strings.Count(last.Content, "Look at these files") != 1 {
		t.Errorf("the files are named more than once: %q", last.Content)
	}
	eventually(t, "the hub to save the chat", func() bool {
		saved := raw(f.hub).Chat(testOwner(t, f.hub).Org, f.creds.UserID)
		return len(saved) == 2 && len(saved[0].Attachments) == 1 && saved[0].Attachments[0].ID == a.ID
	})

	// The runner cleaned it up: the next turn sends it again.
	if err := os.RemoveAll(filepath.Join(f.runner.UploadRoot, a.ID)); err != nil {
		t.Fatal(err)
	}
	q = append(q, agent.ChatMessage{Role: "assistant", Content: "hi"}, agent.ChatMessage{Role: "user", Content: "and again"})
	msgs := withFiles(nil, q)["messages"].([]agent.ChatMessage)
	msgs[0].Attachments = []model.Attachment{{ID: a.ID}}
	if kinds, texts := chatTurn(t, f.ownerWS, map[string]any{"messages": msgs}); kinds[len(kinds)-1] != "done" {
		t.Fatalf("second turn: %v %q", kinds, texts)
	}
	if got, ok := f.runnerCopy(t, a); !ok || got != "%PDF-1.4 the spec" {
		t.Errorf("not sent again: %q %v", got, ok)
	}
}

// A file larger than uploads may be is refused before the turn, and so is
// any file for a runner too old to take them, saying to update it; the
// question goes back to the user, and nothing runs.
func TestChatOnRunnerRefusesFilesItCantSend(t *testing.T) {
	parallel(t)

	f, pc := chatFilesFleet(t)
	q := []agent.ChatMessage{{Role: "user", Content: "read this"}}

	big := f.upload(t, "big.log", "x")
	if err := os.Truncate(big.Path, maxUpload+1); err != nil {
		t.Fatal(err)
	}
	kinds, texts := chatTurn(t, f.ownerWS, withFiles(nil, q, big))
	if kinds[len(kinds)-1] != "error" || !strings.Contains(texts[len(texts)-1], "too big") || !strings.Contains(texts[len(texts)-1], "20 MB") {
		t.Fatalf("a file too big: %v %q", kinds, texts)
	}
	if _, ok := f.runnerCopy(t, big); ok {
		t.Error("the runner got a file too big")
	}

	f.oldRunner.Store(true)
	a := f.upload(t, "shot.png", "\x89PNG")
	kinds, texts = chatTurn(t, f.ownerWS, withFiles(nil, q, a))
	if kinds[len(kinds)-1] != "error" || !strings.Contains(texts[len(texts)-1], "too old") || !strings.Contains(texts[len(texts)-1], "update") {
		t.Fatalf("an old runner: %v %q", kinds, texts)
	}
	if _, n := pc.seen(); n != 0 {
		t.Errorf("the runner ran %d turns with files it couldn't take", n)
	}
	// Without files, the old runner still chats.
	if kinds, texts := chatTurn(t, f.ownerWS, nil); kinds[len(kinds)-1] != "done" {
		t.Fatalf("old runner without files: %v %q", kinds, texts)
	}
}

// A goal's chat on the caller's runner takes files the same way.
func TestGoalChatOnRunnerTakesAttachedFiles(t *testing.T) {
	parallel(t)

	f, pc := chatFilesFleet(t)
	hp := project(t, f.hub, "web")
	if _, err := raw(f.hub).UpdateProject(hp.ID, func(p *model.Project) error { p.RunsOn = []string{"any"}; return nil }); err != nil {
		t.Fatal(err)
	}
	clone := filepath.Join(f.runner.ProjectRoot, "web")
	if _, err := raw(f.runner).CreateProject(model.Project{ID: store.NewID(), Name: "web", Path: clone, DefaultBranch: "main", HubProjectID: hp.ID, HubCheckout: model.HubCloned}); err != nil {
		t.Fatal(err)
	}
	g, err := raw(f.hub).CreateGoal(model.Goal{ProjectID: hp.ID, Title: "Storage", Description: "Add storage", Status: model.GoalPaused})
	if err != nil {
		t.Fatal(err)
	}
	a := f.upload(t, "schema.md", "# tables")
	q := []agent.ChatMessage{{Role: "user", Content: "use this schema"}}
	kinds, texts := chatTurn(t, f.ownerWS, withFiles(map[string]any{"goal": g.ID}, q, a))
	if kinds[len(kinds)-1] != "done" {
		t.Fatalf("goal chat with a file: %v %q", kinds, texts)
	}
	if got, ok := f.runnerCopy(t, a); !ok || got != "# tables" {
		t.Fatalf("the runner's copy: %q %v", got, ok)
	}
	last, _ := pc.seen()
	if local := filepath.Join(f.runner.UploadRoot, a.ID, a.Name); !strings.Contains(last.Content, local) || !strings.Contains(last.Content, "<goal ") {
		t.Errorf("the coordinator wasn't given the runner's copy %s: %q", local, last.Content)
	}

	f.oldRunner.Store(true)
	if kinds, texts := chatTurn(t, f.ownerWS, withFiles(map[string]any{"goal": g.ID}, q, a)); kinds[len(kinds)-1] != "error" || !strings.Contains(texts[len(texts)-1], "too old") {
		t.Fatalf("goal chat on an old runner: %v %q", kinds, texts)
	}
}

// The runner's side of the hand-off: which files it lacks, only for its
// owner's chat, and only files Dash takes.
func TestRunnerSaysWhichChatFilesItLacks(t *testing.T) {
	parallel(t)

	s, h, _ := runnerServer(t)
	s.UploadRoot, s.HubUser = t.TempDir(), 42
	ask := func(user, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/hub/chat-files", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if user != "" {
			r.Header.Set(tunnel.UserHeader, user)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	files := `{"files":[{"id":"0123456789ab","name":"a.pdf","size":3}]}`
	if w := ask("7", files); w.Code != http.StatusForbidden {
		t.Errorf("for someone else: %d %s", w.Code, w.Body)
	}
	if w := ask("42", files); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"missing":["0123456789ab"]`) {
		t.Fatalf("a file not here: %d %s", w.Code, w.Body)
	}
	if w := hubCall(h, "PUT", "/api/hub/uploads/0123456789ab?name=a.pdf", "pdf"); w.Code != http.StatusCreated {
		t.Fatalf("send it: %d %s", w.Code, w.Body)
	}
	if w := ask("42", files); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"missing":[]`) {
		t.Errorf("a file here: %d %s", w.Code, w.Body)
	}
	for _, body := range []string{
		`{"files":[{"id":"0123456789ab","name":"run.sh","size":3}]}`,
		`{"files":[{"id":"../../etc","name":"a.pdf","size":3}]}`,
		`{"files":[{"id":"0123456789ac","name":"a.pdf","size":` + strconv.Itoa(maxUpload+1) + `}]}`,
	} {
		if w := ask("42", body); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
}
