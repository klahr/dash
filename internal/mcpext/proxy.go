package mcpext

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
)

// MaxRequest bounds one MCP request a run sends (it is kept to send again
// after a token refresh).
const MaxRequest = 4 << 20

// RequestHeaders are the headers of a run's MCP request passed on to the
// server (and from a runner to its hub); ResponseHeaders those of the
// answer passed back. Nothing else: not the run's token, not cookies.
var (
	RequestHeaders  = []string{"Content-Type", "Accept", "Mcp-Session-Id", "Mcp-Protocol-Version", "Last-Event-Id"}
	ResponseHeaders = []string{"Content-Type", "Mcp-Session-Id", "Cache-Control"}
)

// Serve passes r, a Streamable HTTP MCP request of a run of user's, on to
// user's connection id, with the connection's token, and streams the
// answer back. The caller has checked that the run is user's. A
// connection of another user is answered as one that doesn't exist.
func (m *Manager) Serve(w http.ResponseWriter, r *http.Request, user int64, id string) {
	m.init()
	switch r.Method {
	case http.MethodPost, http.MethodGet, http.MethodDelete:
	default:
		w.Header().Set("Allow", "POST, GET, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	c, err := m.own(user, id)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			slog.Warn("mcp: read a connection", "connection", id, "err", err)
		}
		http.Error(w, "no such MCP server for this run's user", http.StatusNotFound)
		return
	}
	var body []byte
	if r.Method == http.MethodPost {
		if body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, MaxRequest)); err != nil {
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
			return
		}
	}
	tok, err := m.Token(r.Context(), c, false)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	res, err := m.upstream(r, c.URL, tok, body)
	if err == nil && res.StatusCode == http.StatusUnauthorized && tok != "" {
		// Revoked or expired early: refresh once and try again.
		res.Body.Close()
		if tok, err = m.Token(r.Context(), c, true); err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		res, err = m.upstream(r, c.URL, tok, body)
	}
	if err != nil {
		if r.Context().Err() == nil {
			slog.Info("mcp: proxy", "connection", c.ID, "server", hostOf(c.URL), "err", err)
		}
		http.Error(w, "the MCP server can't be reached: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized {
		// Not a 401 to the run: Claude Code would try to sign in to Dash.
		http.Error(w, "the MCP server refused Dash's token: reconnect it in Dash, under Account → MCP servers", http.StatusBadGateway)
		return
	}
	Stream(w, res)
}

// upstream sends r (body for a POST) to url with token.
func (m *Manager) upstream(r *http.Request, url, token string, body []byte) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, url, rd)
	if err != nil {
		return nil, err
	}
	CopyHeaders(req.Header, r.Header, RequestHeaders)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return m.Proxy.Do(req)
}

// CopyHeaders copies the headers names of from to to.
func CopyHeaders(to, from http.Header, names []string) {
	for _, k := range names {
		if v := from.Values(k); len(v) > 0 {
			to[http.CanonicalHeaderKey(k)] = v
		}
	}
}

// Stream answers w with res: its status, ResponseHeaders and its body as it
// comes (an event stream flushed as each part arrives).
func Stream(w http.ResponseWriter, res *http.Response) {
	CopyHeaders(w.Header(), res.Header, ResponseHeaders)
	w.WriteHeader(res.StatusCode)
	rc := http.NewResponseController(w)
	sse := strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream")
	buf := make([]byte, 32<<10)
	for {
		n, err := res.Body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if sse {
				_ = rc.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}
