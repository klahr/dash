package api

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/klahr/dash/internal/branding"
)

// The app's own paths (a view, a task, a card) serve the app's page, as /
// does, so a reload or a shared link opens it; any other path still 404s,
// and the API, assets and other pages are what they were.
func TestAppPathsServeTheApp(t *testing.T) {
	s, h := brandedServer(t, branding.Config{})
	h = loggedIn(t, h)
	root := get(t, h, "/")
	if root.Code != http.StatusOK || !strings.Contains(root.Body.String(), `src="/app.js"`) {
		t.Fatalf("/: %d", root.Code)
	}
	for _, p := range []string{
		"/p/abc", "/p/abc/board", "/p/abc/history", "/p/abc/tasks/t1", "/p/abc/goals/g1", "/p/abc/history/0123abc",
		"/p/abc/issues/i1", "/p/abc@other%20computer/files", "/planning", "/planning/cards/c1", "/p/abc/board?board=b1",
	} {
		w := get(t, h, p)
		if w.Code != http.StatusOK || w.Body.String() != root.Body.String() {
			t.Errorf("%s: %d, the app's page: %v", p, w.Code, w.Body.String() == root.Body.String())
			continue
		}
		if !strings.Contains(w.Body.String(), s.version()) || w.Header().Get("Cache-Control") != "no-cache" ||
			!strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
			t.Errorf("%s: not stamped and revalidated as /: %q %q", p, w.Header().Get("Cache-Control"), w.Header().Get("Content-Type"))
		}
		if w.Header().Get(AppShellHeader) != "1" {
			t.Errorf("%s: not marked as the app's shell", p)
		}
	}
	// The service worker caches only the app's page as its shell.
	if w := get(t, h, "/login.html"); w.Code != http.StatusOK || w.Header().Get(AppShellHeader) != "" {
		t.Errorf("/login.html: %d, marked as the shell: %q", w.Code, w.Header().Get(AppShellHeader))
	}
	for _, p := range []string{"/p", "/p/", "/p/abc/nope", "/p/abc/tasks", "/p/abc/tasks/t1/more", "/planning/", "/planning/cards/", "/nope", "/app/nope.js"} {
		if w := get(t, h, p); w.Code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", p, w.Code)
		}
	}
	if w := get(t, h, "/api/nope"); w.Code == http.StatusOK && strings.Contains(w.Body.String(), "<html") {
		t.Errorf("/api/nope served the app")
	}
	if w := get(t, h, "/style.css"); w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/css") {
		t.Errorf("/style.css: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	if w := get(t, h, "/app/router.js"); w.Code != http.StatusOK {
		t.Errorf("/app/router.js: %d", w.Code)
	}
}

// Signed out, a link into the app goes to the sign-in page, which comes
// back to it (path and query) afterwards.
func TestAppPathSignedOutGoesToLogin(t *testing.T) {
	_, h := brandedServer(t, branding.Config{})
	for _, p := range []string{"/p/abc/tasks/t1", "/planning/cards/c1?tag=ux", "/p/abc/board?board=b1&sheet=settings", "/?project=abc&task=t1"} {
		w := get(t, h, p)
		if want := "/login.html?next=" + url.QueryEscape(p); w.Code != http.StatusSeeOther || w.Header().Get("Location") != want {
			t.Errorf("%s: %d %q, want %q", p, w.Code, w.Header().Get("Location"), want)
		}
	}
	// Not for a plain / or a path that isn't the app's.
	if w := get(t, h, "/"); w.Header().Get("Location") != "/login.html" {
		t.Errorf("/: %q", w.Header().Get("Location"))
	}
	if w := get(t, h, "/p/abc/nope"); w.Header().Get("Location") != "/login.html" {
		t.Errorf("/p/abc/nope: %q", w.Header().Get("Location"))
	}
}

// A planner opening a link into the app gets their Planning page, with
// the card the link opens.
func TestAppPathPlanner(t *testing.T) {
	s, _, _ := boardServer(t)
	h := s.Routes()
	ph, _ := plannerOf(t, s, h)
	for p, want := range map[string]string{
		"/planning":           "/planning.html",
		"/planning/cards/c1":  "/planning.html?card=c1",
		"/p/abc/tasks/t1":     "/planning.html",
		"/planning/cards/a&b": "/planning.html?card=a%26b",
	} {
		if w := do(t, ph, "GET", p, ""); w.Code != http.StatusFound || w.Header().Get("Location") != want {
			t.Errorf("a planner's %s: %d %q, want %q", p, w.Code, w.Header().Get("Location"), want)
		}
	}
}

// A text file goes gzipped to a browser that takes gzip, with its own ETag
// (a reload revalidates it to a 304), and plain to one that doesn't, to a
// Range request and for an image or a tiny file.
func TestStaticGzip(t *testing.T) {
	big := strings.Repeat("export const x = 1;\n", 500)
	s := &Server{Static: fstest.MapFS{"app.js": {Data: []byte(big)}, "tiny.js": {Data: []byte("1")}, "logo.png": {Data: []byte(big)}}}
	h := s.static()
	serve := func(path string, header ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		for i := 0; i+1 < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	w := serve("/app.js", "Accept-Encoding", "gzip, deflate, br")
	if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "gzip" || w.Header().Get("Vary") != "Accept-Encoding" ||
		!strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") {
		t.Fatalf("gzip: %d %q %q %q", w.Code, w.Header().Get("Content-Encoding"), w.Header().Get("Vary"), w.Header().Get("Content-Type"))
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(zr); err != nil || string(b) != big {
		t.Fatalf("gunzipped: %v, same: %v", err, string(b) == big)
	}
	etag := w.Header().Get("ETag")
	if etag != `"`+s.version()+`-gzip"` {
		t.Errorf("gzip ETag %q", etag)
	}
	if w := serve("/app.js", "Accept-Encoding", "gzip", "If-None-Match", etag); w.Code != http.StatusNotModified {
		t.Errorf("revalidated: %d, want 304", w.Code)
	}

	for _, c := range []struct{ path, accept, rng string }{
		{"/app.js", "", ""}, {"/app.js", "gzip;q=0, br", ""}, {"/app.js", "*;q=0", ""}, {"/app.js", "gzip", "bytes=0-9"},
		{"/tiny.js", "gzip", ""}, {"/logo.png", "gzip", ""},
	} {
		w := serve(c.path, "Accept-Encoding", c.accept, "Range", c.rng)
		if w.Code/100 != 2 || w.Header().Get("Content-Encoding") != "" || w.Header().Get("ETag") != `"`+s.version()+`"` {
			t.Errorf("%s %q %q: %d %q %q, want plain", c.path, c.accept, c.rng, w.Code, w.Header().Get("Content-Encoding"), w.Header().Get("ETag"))
		}
	}
	if w := serve("/nope.js", "Accept-Encoding", "gzip"); w.Code != http.StatusNotFound {
		t.Errorf("/nope.js: %d", w.Code)
	}
	// Only real files are cached: a made-up path leaves nothing behind.
	if _, ok := s.gzipped.Load("nope.js"); ok {
		t.Error("a missing file was cached")
	}
	if _, ok := s.gzipped.Load("tiny.js"); !ok {
		t.Error("a real file that isn't worth compressing wasn't cached")
	}
}

// A gzipped file whose extension Go's MIME table may not name (.txt, .map)
// gets the type of its plain content, not application/x-gzip sniffed from
// the compressed bytes.
func TestStaticGzipContentType(t *testing.T) {
	big := strings.Repeat("Copyright notice, plain text.\n", 100)
	s := &Server{Static: fstest.MapFS{"OFL.txt": {Data: []byte(big)}, "app.js.map": {Data: []byte(big)}}}
	h := s.static()
	for _, p := range []string{"/OFL.txt", "/app.js.map"} {
		r := httptest.NewRequest("GET", p, nil)
		r.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		plain := httptest.NewRecorder()
		h.ServeHTTP(plain, httptest.NewRequest("GET", p, nil))
		ct := w.Header().Get("Content-Type")
		if w.Header().Get("Content-Encoding") != "gzip" || ct == "" || ct == "application/x-gzip" || ct != plain.Header().Get("Content-Type") {
			t.Errorf("%s: %q %q, plain %q", p, w.Header().Get("Content-Encoding"), ct, plain.Header().Get("Content-Type"))
		}
	}
}

func TestAcceptsGzip(t *testing.T) {
	for v, want := range map[string]bool{
		"gzip": true, "gzip, deflate, br": true, "br;q=1.0, GZIP;q=0.5": true, "*": true, "x-gzip": true,
		"": false, "br": false, "identity": false, "gzip;q=0": false, "gzip; q=0.000": false, "*;q=0": false, "*, gzip;q=0": false,
	} {
		if got := acceptsGzip([]string{v}); got != want {
			t.Errorf("%q: %v, want %v", v, got, want)
		}
	}
}
