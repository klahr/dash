package api

import (
	"context"
	"maps"
	"net/http"
	"testing"

	"github.com/klahr/dash/internal/agent"
	"github.com/klahr/dash/internal/mcptools"
)

// imageChat shows img (show_image, as the chat's tool would), then says "Here."
type imageChat struct{ img mcptools.File }

func (c imageChat) Stream(_ context.Context, _ string, _ []agent.ChatMessage, emit func(agent.ChatDelta)) error {
	emit(agent.ChatDelta{Kind: "tool_use", ID: "u1", Tool: "mcp__dash_board__show_image"})
	img := c.img
	emit(agent.ChatDelta{Kind: "tool_result", ID: "u1", Text: "shown", File: &img})
	emit(agent.ChatDelta{Kind: "text", Text: "Here."})
	emit(agent.ChatDelta{Kind: "done"})
	return nil
}

// An image the chat shows is stored as an upload of the chat's org: the
// client gets the upload, not the image, and the answer is saved with it,
// which the next turn tells Claude about.
func TestProjectChatSavesShownImage(t *testing.T) {
	s, _, p := boardServer(t)
	s.UploadRoot = t.TempDir()
	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
	s.Chat = imageChat{mcptools.File{Name: "my chart.png", Type: "image/png", Data: []byte(png)}}
	h := asOwnerHandler(t, s)
	owner := testOwner(t, s)

	conn := chatSocket(t, s)
	if err := conn.WriteJSON(map[string]any{"type": "send", "project": p.ID, "base": 0, "messages": []agent.ChatMessage{cmdMsg("draw a chart")}}); err != nil {
		t.Fatal(err)
	}
	var got *agent.ChatDelta
	for _, d := range readTurn(t, conn, 0) {
		if d.Kind == "tool_result" {
			got = &d
		}
	}
	if got == nil || got.File != nil || got.Attachment == nil || got.Attachment.Name != "my-chart.png" || got.Attachment.Type != "image/png" {
		t.Fatalf("tool_result the client got: %+v", got)
	}
	a := got.Attachment
	msgs := raw(s).ProjectChat(p.ID, owner.User)
	if len(msgs) != 2 || msgs[1].Content != "Here." || len(msgs[1].Attachments) != 1 || msgs[1].Attachments[0].ID != a.ID {
		t.Fatalf("saved: %+v", msgs)
	}
	w := send(h, "GET", "/api/uploads/"+a.ID+"/"+a.Name, "")
	if w.Code != http.StatusOK || w.Body.String() != png || w.Header().Get("Content-Type") != "image/png" {
		t.Errorf("GET the upload: %d %q %s", w.Code, w.Body, w.Header().Get("Content-Type"))
	}
	if hist := withAttachments(msgs); hist[1].Content != "Here.\n\n[Shown to the user: my-chart.png]" {
		t.Errorf("Claude's copy of its answer: %q", hist[1].Content)
	}
}

// A PDF or a text file the chat shows (show_file) is stored and saved with
// the reply as an image is: the client gets the upload, which serves the
// file back.
func TestProjectChatSavesShownFile(t *testing.T) {
	s, _, p := boardServer(t)
	s.UploadRoot = t.TempDir()
	pdf := "%PDF-1.7\n%%EOF\n"
	s.Chat = imageChat{mcptools.File{Name: "report.pdf", Type: "application/pdf", Data: []byte(pdf)}}
	h := asOwnerHandler(t, s)
	owner := testOwner(t, s)

	conn := chatSocket(t, s)
	if err := conn.WriteJSON(map[string]any{"type": "send", "project": p.ID, "base": 0, "messages": []agent.ChatMessage{cmdMsg("write a report")}}); err != nil {
		t.Fatal(err)
	}
	var got *agent.ChatDelta
	for _, d := range readTurn(t, conn, 0) {
		if d.Kind == "tool_result" {
			got = &d
		}
	}
	if got == nil || got.File != nil || got.Attachment == nil || got.Attachment.Name != "report.pdf" || got.Attachment.Type != "application/pdf" {
		t.Fatalf("tool_result the client got: %+v", got)
	}
	a := got.Attachment
	msgs := raw(s).ProjectChat(p.ID, owner.User)
	if len(msgs) != 2 || len(msgs[1].Attachments) != 1 || msgs[1].Attachments[0].ID != a.ID {
		t.Fatalf("saved: %+v", msgs)
	}
	w := send(h, "GET", "/api/uploads/"+a.ID+"/"+a.Name, "")
	if w.Code != http.StatusOK || w.Body.String() != pdf || w.Header().Get("Content-Type") != "application/pdf" {
		t.Errorf("GET the upload: %d %q %s", w.Code, w.Body, w.Header().Get("Content-Type"))
	}
}

// saveFile stores every kind uploads take, when it holds what its name
// says, and nothing else.
func TestSaveFile(t *testing.T) {
	s, _, _ := boardServer(t)
	s.UploadRoot = t.TempDir()
	sv := s.as(Caller{User: testOwner(t, s).User, Org: testOwner(t, s).Org})
	for _, f := range []mcptools.File{
		{Name: "chart.png", Type: "image/png", Data: []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")},
		{Name: "doc.pdf", Type: "application/pdf", Data: []byte("%PDF-1.4")},
		{Name: "notes.txt", Type: "text/plain", Data: []byte("hi")},
		{Name: "notes.md", Type: "text/markdown", Data: []byte("# hi")},
		{Name: "run.log", Type: "text/plain", Data: []byte("ok")},
		{Name: "data.json", Type: "application/json", Data: []byte("{}")},
		{Name: "rows.csv", Type: "text/csv", Data: []byte("a,b")},
	} {
		a, err := sv.saveFile(f)
		if err != nil || a.Name != f.Name || a.Type != f.Type || a.Size != int64(len(f.Data)) {
			t.Errorf("saveFile(%s) = %+v, %v", f.Name, a, err)
			continue
		}
		if found, err := sv.findUpload(a.ID); err != nil || found.Type != f.Type {
			t.Errorf("upload of %s: %+v, %v", f.Name, found, err)
		}
	}
	for _, f := range []mcptools.File{
		{Name: "page.html", Type: "image/png", Data: []byte("<script>")},
		{Name: "doc.pdf", Type: "application/pdf", Data: []byte("<html>%PDF-1.4")},
		{Name: "notes.txt", Type: "text/plain", Data: []byte("\xff\xfe\x00")},
		{Name: "chart.png", Type: "image/png", Data: []byte("%PDF-1.4")},
		{Name: "big.txt", Type: "text/plain", Data: make([]byte, maxUpload+1)},
	} {
		if a, err := sv.saveFile(f); err == nil {
			t.Errorf("saved %s as %+v", f.Name, a)
		}
	}
}

// show_file shows exactly the kinds uploads take, up to the same size.
func TestShowFileTakesUploadTypes(t *testing.T) {
	if !maps.Equal(uploadTypes, mcptools.FileTypes) {
		t.Errorf("uploadTypes %v, show_file's %v", uploadTypes, mcptools.FileTypes)
	}
	if maxUpload != mcptools.MaxFile {
		t.Errorf("uploads take %d bytes, show_file %d", maxUpload, mcptools.MaxFile)
	}
}
