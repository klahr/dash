package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klahr/dash/internal/mcptools"
	"github.com/klahr/dash/internal/testbin"
)

// TestShownFileDelta: a show_image or show_file call that worked carries
// the file, read here, where the chat runs; a failed call, a show_image of
// a file that isn't an image and other tools' results carry none.
func TestShownFileDelta(t *testing.T) {
	testbin.SkipOnWindows(t, "runs a #!/bin/sh stand-in for claude")
	dir := t.TempDir()
	img := filepath.Join(dir, "chart.png")
	png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
	if err := os.WriteFile(img, []byte(png), 0o600); err != nil {
		t.Fatal(err)
	}
	pdf := filepath.Join(dir, "report.pdf")
	if err := os.WriteFile(pdf, []byte("%PDF-1.7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	msg := func(role, content string) string {
		return fmt.Sprintf(`{"type":%q,"message":{"content":[%s]}}`, role, content)
	}
	lines := []string{
		msg("assistant", `{"type":"tool_use","id":"u1","name":"mcp__dash_board__show_image","input":{"path":"`+img+`"}}`),
		msg("user", `{"type":"tool_result","tool_use_id":"u1","content":"The user sees chart.png in your reply."}`),
		msg("assistant", `{"type":"tool_use","id":"u2","name":"mcp__dash_board__show_image","input":{"path":"/nope.png"}}`),
		msg("user", `{"type":"tool_result","tool_use_id":"u2","content":"there is no file /nope.png","is_error":true}`),
		msg("assistant", `{"type":"tool_use","id":"u3","name":"Read","input":{"file_path":"`+img+`"}}`),
		msg("user", `{"type":"tool_result","tool_use_id":"u3","content":"…"}`),
		msg("assistant", `{"type":"tool_use","id":"u4","name":"mcp__dash_board__show_file","input":{"path":"`+pdf+`"}}`),
		msg("user", `{"type":"tool_result","tool_use_id":"u4","content":"The user sees report.pdf in your reply."}`),
		msg("assistant", `{"type":"tool_use","id":"u5","name":"mcp__dash_board__show_image","input":{"path":"`+pdf+`"}}`),
		msg("user", `{"type":"tool_result","tool_use_id":"u5","content":"…"}`),
		`{"type":"result","subtype":"success","is_error":false,"result":""}`,
	}
	bin := filepath.Join(dir, "claude")
	script := "#!/bin/sh\ncat >/dev/null\ncat <<'EOF'\n" + strings.Join(lines, "\n") + "\nEOF\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	images := map[string]*mcptools.File{}
	err := ClaudeCodeChat{Bin: bin}.Stream(context.Background(), dir, []ChatMessage{{Role: "user", Content: "draw"}}, func(d ChatDelta) {
		if d.Kind == "tool_result" {
			images[d.ID] = d.File
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := images["u1"]; got == nil || got.Name != "chart.png" || got.Type != "image/png" || string(got.Data) != png {
		t.Errorf("show_image's image: %+v", got)
	}
	if got := images["u4"]; got == nil || got.Name != "report.pdf" || got.Type != "application/pdf" {
		t.Errorf("show_file's file: %+v", got)
	}
	if len(images) != 5 || images["u2"] != nil || images["u3"] != nil || images["u5"] != nil {
		t.Errorf("images on other results: %+v", images)
	}
}
