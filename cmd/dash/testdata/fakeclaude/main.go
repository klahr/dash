// Command fakeclaude stands in for Claude Code in tests that run dash's
// binaries: it answers the way dash calls `claude -p` for a title, a split, a chat
// turn, a scan and a task, and records each call in $FAKECLAUDE_LOG.
//
// A task reports an issue through the board tools dash gives it (the
// "dash_board" server of --mcp-config) and writes a file, so the test can see
// both on the hub. A task whose prompt says "ask permission" first asks to
// run a command through dash's --permission-prompt-tool and writes the
// answer to permission.txt; one whose prompt says "ask a question" asks two
// questions with AskUserQuestion through the same tool and writes the
// answers it got to question.txt; a resumed run (rework) writes the notes it got
// to rework-by-runner.txt. A live edit in a preview writes the colour its
// request ends with into style.css. A chat turn that wakes a goal's coordinator to plan
// proposes a plan, or asks a question (see "chat" below).
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func main() {
	args := os.Args[1:]
	stdin, _ := io.ReadAll(os.Stdin)
	has := func(a string) bool { return slices.Contains(args, a) }
	// The restart marker as a program the runner starts sees it, one quoted
	// line per call: the runner clears it (runnerctl.RestartedEnv).
	if f := os.Getenv("FAKECLAUDE_RESTARTED_LOG"); f != "" {
		if lf, err := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			fmt.Fprintf(lf, "%q\n", os.Getenv("DASH_RUNNER_RESTARTED"))
			lf.Close()
		}
	}
	// Dash's check of the CLI (internal/claudecli): its version, and -p
	// without a prompt, which Claude Code refuses.
	if has("--version") {
		fmt.Println("2.1.0 (Claude Code)")
		return
	}
	if len(bytes.TrimSpace(stdin)) == 0 {
		fmt.Fprintln(os.Stderr, "Error: Input must be provided either through stdin or as a prompt argument when using --print")
		os.Exit(1)
	}
	kind := "task"
	switch {
	case has("text"): // --output-format text: titles, summaries, clean-ups
		kind = "small"
	case has("--include-partial-messages"):
		kind = "chat"
	case strings.Contains(string(stdin), "You are making a small change to a web app"):
		kind = "live"
	case has("dontAsk"):
		kind = "scan"
	}
	if f := os.Getenv("FAKECLAUDE_LOG"); f != "" {
		wd, _ := os.Getwd()
		if lf, err := os.OpenFile(f, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			fmt.Fprintf(lf, "%s %s\n", kind, wd)
			lf.Close()
		}
	}
	switch kind {
	case "small":
		// A plan's interviewer: one question with a suggested answer, and a
		// brief; once that is answered, no more questions and the brief is
		// ready.
		if i := slices.Index(args, "--system-prompt"); i >= 0 && i+1 < len(args) && strings.Contains(args[i+1], "project brief") {
			if strings.Contains(string(stdin), "Start the interview") {
				fmt.Println(`{"note": "You didn't mention login: single user or accounts?", "questions": [{"id": "r1q1", "topic": "auth", ` +
					`"text": "Single user or accounts?", "default": "Single user", "options": ["Single user", "Accounts"], "missing": true}], ` +
					`"topics": [{"id": "users", "status": "done"}], "brief": "# Fake plan\nA thing.\n## Auth & accounts\n_Open:_ login", ` +
					`"open_questions": ["Login?"], "verdict": {"ready": false, "summary": "Login is open."}}`)
				return
			}
			fmt.Println(`{"note": "That's enough to start.", "questions": [], "topics": [{"id": "auth", "status": "done"}], ` +
				`"brief": "# Fake plan\nA thing.\n## Auth & accounts\nSingle user.\n## Platform & stack\nGo.", ` +
				`"open_questions": [], "verdict": {"ready": true, "summary": "Enough to start.", "can_wait": ["Hosting"]}}`)
			return
		}
		// A feature brief's interviewer: the same, with a feature's topics.
		if i := slices.Index(args, "--system-prompt"); i >= 0 && i+1 < len(args) && strings.Contains(args[i+1], "feature brief") {
			if strings.Contains(string(stdin), "Start the interview") {
				fmt.Println(`{"note": "You didn't say who may use it: everyone, or admins only?", "questions": [{"id": "r1q1", "topic": "problem", ` +
					`"text": "Who may use it?", "default": "Everyone", "options": ["Everyone", "Admins only"], "missing": true}], ` +
					`"topics": [{"id": "behaviour", "status": "done"}], "brief": "# Fake feature\nA thing.\n## Problem & who it's for\n_Open:_ who", ` +
					`"open_questions": ["Who?"], "verdict": {"ready": false, "summary": "Who is open."}}`)
				return
			}
			fmt.Println(`{"note": "That's enough to build it.", "questions": [], "topics": [{"id": "problem", "status": "done"}], ` +
				`"brief": "# Fake feature\nA thing.\n## Problem & who it's for\nEveryone.\n## Done when\nA test passes.", ` +
				`"open_questions": [], "verdict": {"ready": true, "summary": "Enough to build it."}}`)
			return
		}
		// Group & combine's: the first two drafts in one group, the next
		// two in another, the rest alone.
		if i := slices.Index(args, "--system-prompt"); i >= 0 && i+1 < len(args) && strings.Contains(args[i+1], "groups to combine") {
			var ids []string
			_, drafts, _ := strings.Cut(string(stdin), "Drafts:\n")
			for _, l := range strings.Split(drafts, "\n") {
				var d struct {
					ID string `json:"id"`
				}
				if json.Unmarshal([]byte(l), &d) == nil && d.ID != "" {
					ids = append(ids, d.ID)
				}
			}
			var groups []map[string]any
			for n := 0; n+1 < len(ids) && n < 4; n += 2 {
				groups = append(groups, map[string]any{"name": fmt.Sprintf("Fake group %d", n/2+1), "ids": ids[n : n+2]})
			}
			out, _ := json.Marshal(groups)
			fmt.Println(string(out))
			return
		}
		// A split's system prompt asks for JSON: two tasks, the second
		// building on the first.
		if i := slices.Index(args, "--system-prompt"); i >= 0 && i+1 < len(args) && strings.Contains(args[i+1], "JSON") {
			fmt.Println(`[{"title": "Add the users table", "prompt": "Create the users table."},` +
				` {"title": "Add the signup form", "prompt": "Build the signup form on the users table.", "after": [1]}]`)
			return
		}
		fmt.Println("Title from the runner")
	case "chat":
		// "draft task: <title>" (the latest message) makes a draft with the
		// board's create_todo, shown as Claude Code shows a tool call.
		latest := string(stdin)
		if _, after, ok := strings.Cut(latest, "Reply to my latest message:"); ok {
			latest = after
		}
		// A goal's coordinator, woken to plan: a goal whose description says
		// "Ask first: <question>" asks it with ask_user; any other proposes a
		// plan of two tasks with propose_plan.
		if strings.Contains(latest, "propose a plan with propose_plan") {
			tool, input := "propose_plan", map[string]any{"tasks": []any{
				map[string]any{"title": "Add the export", "prompt": "Write the **CSV** export."},
				map[string]any{"title": "Link it", "prompt": "Link the export from the invoices page.", "after": []int{0}}},
				"why": "The export first, then the link to it."}
			if _, q, ok := strings.Cut(latest, "Ask first: "); ok {
				tool, input = "ask_user", map[string]any{"question": firstLine(q)}
			}
			if _, err := callTool(args, "dash_board", tool, input); err != nil {
				fmt.Fprintln(os.Stderr, tool+":", err)
				os.Exit(1)
			}
		}
		if _, title, ok := strings.Cut(latest, "draft task: "); ok {
			title = firstLine(title)
			input := map[string]any{"title": title, "prompt": "Made in the chat: " + title, "draft": true}
			out, err := callTool(args, "dash_board", "create_todo", input)
			if err != nil {
				fmt.Fprintln(os.Stderr, "create_todo:", err)
				os.Exit(1)
			}
			id := fmt.Sprintf("toolu_%d", time.Now().UnixNano())
			line(map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]any{
				{"type": "tool_use", "id": id, "name": "mcp__dash_board__create_todo", "input": input}}}})
			line(map[string]any{"type": "user", "message": map[string]any{"content": []map[string]any{
				{"type": "tool_result", "tool_use_id": id, "content": toolText(out)}}}})
		}
		// "show files" shows a PNG (show_image), and a PDF and a Markdown
		// file (show_file), which it writes first.
		if strings.Contains(latest, "show files") {
			dir, err := os.MkdirTemp("", "fakeclaude-show")
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			for _, f := range []struct{ tool, name, data string }{
				{"show_image", "chart.png", onePixelPNG},
				{"show_file", "report.pdf", helloPDF()},
				{"show_file", "notes.md", "# Notes\n\nShown with **show_file**.\n"},
			} {
				p := filepath.Join(dir, f.name)
				if err := os.WriteFile(p, []byte(f.data), 0o600); err != nil {
					fmt.Fprintln(os.Stderr, err)
					os.Exit(1)
				}
				input := map[string]any{"path": p}
				out, err := callTool(args, "dash_board", f.tool, input)
				if err != nil {
					fmt.Fprintln(os.Stderr, f.tool+":", err)
					os.Exit(1)
				}
				id := fmt.Sprintf("toolu_%d", time.Now().UnixNano())
				line(map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]any{
					{"type": "tool_use", "id": id, "name": "mcp__dash_board__" + f.tool, "input": input}}}})
				line(map[string]any{"type": "user", "message": map[string]any{"content": []map[string]any{
					{"type": "tool_result", "tool_use_id": id, "content": toolText(out)}}}})
			}
		}
		line(map[string]any{"type": "stream_event", "event": map[string]any{"type": "message_start"}})
		// "code reply": a Go block, closed, and a shell block whose closing
		// fence waits while $FAKECLAUDE_LOG.chat-hold exists.
		if strings.Contains(latest, "code reply") {
			delta := func(text string) {
				line(map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_delta",
					"delta": map[string]any{"type": "text_delta", "text": text}}})
			}
			delta("Code:\n\n```go\nfunc main() {}\n```\n\n```sh\necho \"hi\" # greet\n")
			for f := os.Getenv("FAKECLAUDE_LOG"); f != ""; time.Sleep(50 * time.Millisecond) {
				if _, err := os.Stat(f + ".chat-hold"); err != nil {
					break
				}
			}
			delta("```\n")
			result("Code")
			return
		}
		line(map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_delta",
			"delta": map[string]any{"type": "text_delta", "text": "Hello from the runner"}}})
		// A reply stays streaming while $FAKECLAUDE_LOG.chat-hold exists.
		for f := os.Getenv("FAKECLAUDE_LOG"); f != ""; time.Sleep(50 * time.Millisecond) {
			if _, err := os.Stat(f + ".chat-hold"); err != nil {
				break
			}
		}
		result("Hello from the runner")
	case "live":
		// A live edit in a preview: the colour the request ends with goes
		// into style.css, as h1's.
		_, change, _ := strings.Cut(string(stdin), "The change to make:\n")
		words := strings.Fields(change)
		color := "black"
		if len(words) > 0 {
			color = strings.Trim(words[len(words)-1], ".!")
		}
		if err := os.WriteFile("style.css", []byte("h1 { color: "+color+"; }\n"), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		line(map[string]any{"type": "system", "subtype": "init", "session_id": "fake-live"})
		line(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_use", "id": "t1", "name": "Edit", "input": map[string]any{"file_path": "style.css"}}}}})
		result("Made the heading " + color + " in style.css.")
	case "scan":
		result("Looked around.\n\n```json\n" + `{"findings": [{"title": "Scan finding from the runner", "type": "bug", "severity": "high", ` +
			`"file": "README.md", "line": 1, "details": "found", "fingerprint": "fake:readme"}]}` + "\n```")
	default:
		if _, err := callTool(args, "dash_board", "report_issue", map[string]any{
			"title": "Issue reported by the task on the runner", "type": "bug", "severity": "low"}); err != nil {
			fmt.Fprintln(os.Stderr, "report_issue:", err)
			os.Exit(1)
		}
		hold()
		// A question: the run answers and changes no file.
		if strings.Contains(string(stdin), "answer only") {
			line(map[string]any{"type": "system", "subtype": "init", "session_id": "fake-session"})
			result("The answer is 42.")
			return
		}
		files := map[string]string{"done-by-runner.txt": "done\n"}
		if strings.Contains(string(stdin), "ask permission") {
			out, err := callTool(args, "dash", "permission_prompt", map[string]any{
				"tool_name": "Bash", "input": map[string]any{"command": "echo fake-permission-check"}})
			if err != nil {
				fmt.Fprintln(os.Stderr, "permission_prompt:", err)
				os.Exit(1)
			}
			files["permission.txt"] = behavior(out) + "\n"
		}
		if strings.Contains(string(stdin), "ask a question") {
			out, err := callTool(args, "dash", "permission_prompt", map[string]any{
				"tool_name": "AskUserQuestion", "input": map[string]any{"questions": []any{
					map[string]any{"question": "Which database should the app use?", "header": "Database", "multiSelect": false,
						"options": []any{
							map[string]any{"label": "Postgres", "description": "A server, for many users"},
							map[string]any{"label": "SQLite", "description": "One file, no server"}}},
					map[string]any{"question": "Which tests should I add?", "header": "Tests", "multiSelect": true,
						"options": []any{
							map[string]any{"label": "Unit", "description": "Fast, per function"},
							map[string]any{"label": "Browser", "description": "Slow, end to end"}}},
				}}})
			if err != nil {
				fmt.Fprintln(os.Stderr, "permission_prompt:", err)
				os.Exit(1)
			}
			files["question.txt"] = behavior(out) + " " + answers(out) + "\n"
		}
		if has("--resume") {
			files["rework-by-runner.txt"] = string(stdin)
		}
		for name, content := range files {
			if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
		line(map[string]any{"type": "system", "subtype": "init", "session_id": "fake-session"})
		line(map[string]any{"type": "assistant", "message": map[string]any{"content": []map[string]any{{"type": "text", "text": "Working on: " + firstLine(string(stdin))}}}})
		result("Wrote done-by-runner.txt.")
	}
}

// hold keeps a task running while the file $FAKECLAUDE_HOLD exists, so a
// test can stop the hub or the runner mid-task. Each held run appends its
// pid to $FAKECLAUDE_HOLD.pids first.
func hold() {
	path := os.Getenv("FAKECLAUDE_HOLD")
	if path == "" {
		return
	}
	if _, err := os.Stat(path); err != nil {
		return
	}
	if f, err := os.OpenFile(path+".pids", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		fmt.Fprintln(f, os.Getpid())
		f.Close()
	}
	for {
		if _, err := os.Stat(path); err != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func line(v any) {
	b, _ := json.Marshal(v)
	fmt.Println(string(b))
}

func result(text string) {
	line(map[string]any{"type": "result", "subtype": "success", "is_error": false, "result": text, "num_turns": 1, "total_cost_usd": 0.01, "session_id": "fake-session"})
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// callTool calls a tool on one of the MCP servers of the --mcp-config dash
// passed and returns the response.
func callTool(args []string, server, tool string, arguments map[string]any) ([]byte, error) {
	var url, auth string
	for i, a := range args {
		if a != "--mcp-config" || i+1 >= len(args) {
			continue
		}
		var cfg struct {
			MCPServers map[string]struct {
				URL     string            `json:"url"`
				Headers map[string]string `json:"headers"`
			} `json:"mcpServers"`
		}
		if json.Unmarshal([]byte(args[i+1]), &cfg) != nil {
			continue
		}
		if s, ok := cfg.MCPServers[server]; ok {
			url, auth = s.URL, s.Headers["Authorization"]
		}
	}
	if url == "" {
		return nil, fmt.Errorf("no %s MCP server in %q", server, args)
	}
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{
		"name": tool, "arguments": arguments,
	}})
	req, _ := http.NewRequest("POST", url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", auth)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		out = streamResult(out)
	}
	if res.StatusCode != http.StatusOK || bytes.Contains(out, []byte(`"isError":true`)) || bytes.Contains(out, []byte(`"error"`)) {
		return nil, fmt.Errorf("%s: %s", res.Status, out)
	}
	return out, nil
}

// streamResult is the response in an event stream of a tool call that
// took a while (mcptools' serveStream), as Claude Code reads it: the data of
// its message with an id, after progress notifications and comments.
func streamResult(stream []byte) []byte {
	var out []byte
	for _, line := range strings.Split(string(stream), "\n") {
		data, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		var msg struct {
			ID json.RawMessage `json:"id"`
		}
		if json.Unmarshal([]byte(data), &msg) == nil && len(msg.ID) > 0 {
			out = []byte(strings.TrimSpace(data))
		}
	}
	if out == nil {
		return stream
	}
	return out
}

// toolText is the text of a tools/call response, as Claude Code gives it.
func toolText(out []byte) string {
	var res struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
		} `json:"result"`
	}
	_ = json.Unmarshal(out, &res)
	var b strings.Builder
	for _, c := range res.Result.Content {
		b.WriteString(c.Text)
	}
	return b.String()
}

// answers are the answers in a permission_prompt response's updatedInput,
// as JSON.
func answers(out []byte) string {
	var res struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
		} `json:"result"`
	}
	_ = json.Unmarshal(out, &res)
	for _, c := range res.Result.Content {
		var answer struct {
			UpdatedInput struct {
				Answers json.RawMessage `json:"answers"`
			} `json:"updatedInput"`
		}
		if json.Unmarshal([]byte(c.Text), &answer) == nil && answer.UpdatedInput.Answers != nil {
			return string(answer.UpdatedInput.Answers)
		}
	}
	return "{}"
}

// behavior is "allow" or "deny" from a permission_prompt response.
func behavior(out []byte) string {
	var res struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
		} `json:"result"`
	}
	_ = json.Unmarshal(out, &res)
	for _, c := range res.Result.Content {
		var answer struct{ Behavior string }
		if json.Unmarshal([]byte(c.Text), &answer) == nil && answer.Behavior != "" {
			return answer.Behavior
		}
	}
	return "unknown: " + string(out)
}

// onePixelPNG is a 1×1 red PNG.
const onePixelPNG = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00\x90wS\xde" +
	"\x00\x00\x00\x0cIDATx\x9cc\xf8\xcf\xc0\x00\x00\x03\x01\x01\x00\xc9\xfe\x92\xef\x00\x00\x00\x00IEND\xaeB`\x82"

// helloPDF is a one-page PDF that says "Hello PDF".
func helloPDF() string {
	stream := "BT /F1 24 Tf 72 720 Td (Hello PDF) Tj ET"
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.String()
}
