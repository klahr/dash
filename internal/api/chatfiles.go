package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/klahr/dash/internal/agent"
	"github.com/klahr/dash/internal/dispatch"
	"github.com/klahr/dash/internal/model"
	"github.com/klahr/dash/internal/tunnel"
)

// Files attached to a chat that runs on a runner.
//
// The hub keeps the uploads, where the runner's Claude can't read them. So
// before a turn that runs on a runner, the hub sends the runner the files
// the conversation's questions have (sendChatFiles): it asks which the
// runner lacks (dispatch.ChatFilesPath), then sends those over the tunnel
// (dispatch.UploadPath). The runner keeps them in its own uploads folder,
// under its data directory (never in a checkout, so they aren't committed),
// by the hub's ids. In the turn, the runner names its copies to Claude in
// place of the hub's paths (hubChatAttachments).
//
// The runner keeps no record of the hub's chats, so its copies are removed
// by its clean-up like any upload nothing refers to, a day after a turn last
// used them; a later turn sends them again.

// maxChatFiles is how many files one turn's conversation may send.
const maxChatFiles = 100

// chatFilesOf is the files the questions in history have, each once.
// Claude's own (the images it showed) have no file to read.
func chatFilesOf(history []agent.ChatMessage) []model.Attachment {
	var out []model.Attachment
	seen := map[string]bool{}
	for _, m := range history {
		if m.Role == "assistant" {
			continue
		}
		for _, a := range m.Attachments {
			if a.ID != "" && !seen[a.ID] {
				seen[a.ID] = true
				out = append(out, a)
			}
		}
	}
	return out
}

// errRunnerTooOldForFiles: a runner from before chat files.
func errRunnerTooOldForFiles(runner string) error {
	return fmt.Errorf("%s is too old to take files for the chat: update it (Runners), or send the message without them", runner)
}

// sendChatFiles makes sure runner x has atts, uploads on this hub, for a
// chat turn of user's there. A file larger than uploads may be is refused,
// as is any file for a runner too old to take them; a file gone from the
// hub is left out.
func sendChatFiles(ctx context.Context, fleet *tunnel.Hub, x tunnel.Runner, user int64, atts []model.Attachment) error {
	if len(atts) == 0 {
		return nil
	}
	if fleet == nil {
		return errors.New("no runners connect to this Dash")
	}
	if len(atts) > maxChatFiles {
		return fmt.Errorf("this chat has more than %d attached files: start a new chat to send more", maxChatFiles)
	}
	var req dispatch.ChatFiles
	byID := map[string]model.Attachment{}
	for _, a := range atts {
		info, err := os.Stat(a.Path)
		if err != nil || !info.Mode().IsRegular() {
			continue // gone from the hub: Claude can't read it here either
		}
		if info.Size() > maxUpload {
			return fmt.Errorf("%s is too big to send to %s: files can be at most %d MB", a.Name, x.Name, maxUpload>>20)
		}
		req.Files = append(req.Files, dispatch.ChatFile{ID: a.ID, Name: a.Name, Size: info.Size()})
		byID[a.ID] = a
	}
	if len(req.Files) == 0 {
		return nil
	}
	ctx = tunnel.WithUser(ctx, user)
	var got dispatch.ChatFilesMissing
	err := fleet.Call(ctx, x.ID, http.MethodPost, dispatch.ChatFilesPath, req, &got)
	var ce *tunnel.CallError
	if errors.As(err, &ce) && (ce.Status == http.StatusForbidden && strings.Contains(ce.Msg, "doesn't offer this") || ce.Status == http.StatusNotFound) {
		return errRunnerTooOldForFiles(x.Name)
	}
	if err != nil {
		return fmt.Errorf("sending the attached files: %w", err)
	}
	for _, id := range got.Missing {
		a, ok := byID[id]
		if !ok {
			continue
		}
		f, err := os.Open(a.Path)
		if err != nil {
			return fmt.Errorf("sending %s: %w", a.Name, err)
		}
		err = fleet.Call(ctx, x.ID, http.MethodPut, dispatch.UploadPathFor(a.ID, a.Name), f, nil)
		f.Close()
		if err != nil {
			return fmt.Errorf("sending %s: %w", a.Name, err)
		}
	}
	return nil
}

// hubChatFiles handles dispatch.ChatFilesPath on a runner: of the files the
// hub names for its owner's chat, the ones not here yet. Those here are
// marked used now, so clean-up keeps them while the chat goes on.
func (s *Server) hubChatFiles(w http.ResponseWriter, r *http.Request) {
	sv, ok := s.fromHub(w, r)
	if !ok {
		return
	}
	if err := s.forOwner(r); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	var req dispatch.ChatFiles
	if err := decode(r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if len(req.Files) > maxChatFiles {
		writeErr(w, fmt.Errorf("%w: at most %d files", errBadRequest, maxChatFiles))
		return
	}
	missing := []string{}
	now := time.Now()
	for _, f := range req.Files {
		name := cleanUploadName(f.Name, "")
		if _, ok := uploadTypes[strings.ToLower(filepath.Ext(name))]; !ok || !uploadIDRe.MatchString(f.ID) {
			writeErr(w, fmt.Errorf("%w: %s is not an attachment Dash takes", errBadRequest, f.Name))
			return
		}
		if f.Size > maxUpload {
			writeErr(w, fmt.Errorf("%w: %s is too big: files can be at most %d MB", errBadRequest, name, maxUpload>>20))
			return
		}
		a, err := sv.findUpload(f.ID)
		if err != nil {
			missing = append(missing, f.ID)
			continue
		}
		if a.Name != name {
			writeErr(w, fmt.Errorf("%w: another file has the id %s here", errConflict, f.ID))
			return
		}
		_ = os.Chtimes(filepath.Dir(a.Path), now, now)
	}
	writeJSON(w, http.StatusOK, dispatch.ChatFilesMissing{Missing: missing})
}

// hubChatAttachments is history, a conversation the hub sent, with this
// runner's copies of its files (sent first, see sendChatFiles) in place of
// the hub's: as records, and where the hub named its paths in the text. A
// file that isn't here is left as the hub sent it.
func (sv *service) hubChatAttachments(history []agent.ChatMessage) []agent.ChatMessage {
	out := append([]agent.ChatMessage(nil), history...)
	for i, m := range out {
		if len(m.Attachments) == 0 || m.Role == "assistant" {
			continue
		}
		var pairs []string
		atts := make([]model.Attachment, 0, len(m.Attachments))
		for _, h := range m.Attachments {
			a, err := sv.findUpload(h.ID)
			if err != nil || a.Name != cleanUploadName(h.Name, "") {
				atts = append(atts, h)
				continue
			}
			atts = append(atts, a)
			if h.Path != "" && h.Path != a.Path {
				pairs = append(pairs, h.Path, a.Path)
			}
		}
		out[i].Attachments = atts
		if len(pairs) > 0 {
			out[i].Content = strings.NewReplacer(pairs...).Replace(m.Content)
		}
	}
	return out
}
