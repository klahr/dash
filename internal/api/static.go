package api

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/klahr/dash/internal/applink"
	"github.com/klahr/dash/internal/buildinfo"
)

var (
	versionOnce sync.Once
	versionStr  string
)

// version identifies the frontend build: a hash of every static file. The
// page carries the version it was loaded with and asks /api/version now and
// then, so an installed app notices an update instead of running an old copy.
// It is not the release (buildinfo.Version, also in /api/version): a build
// from source is always "dev", and the version doubles as every static
// file's ETag, so it must change whenever a file does.
func (s *Server) version() string {
	versionOnce.Do(func() {
		h := sha256.New()
		var paths []string
		_ = fs.WalkDir(s.Static, ".", func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				paths = append(paths, p)
			}
			return nil
		})
		sort.Strings(paths)
		for _, p := range paths {
			b, _ := fs.ReadFile(s.Static, p)
			h.Write([]byte(p))
			h.Write(b)
		}
		versionStr = hex.EncodeToString(h.Sum(nil))[:12]
	})
	return versionStr
}

var localeTag = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)

// timeLocale is this machine's time format locale (LC_TIME) as a BCP 47 tag,
// e.g. "sv_SE.UTF-8" -> "sv-SE". Browsers format with their UI language and
// ignore it, so an English browser would show 12-hour times. "" when unset.
func timeLocale() string {
	v := os.Getenv("LC_ALL")
	if v == "" {
		v = os.Getenv("LC_TIME")
	}
	if v == "" {
		v = os.Getenv("LANG")
	}
	v, _, _ = strings.Cut(v, ".")
	v, _, _ = strings.Cut(v, "@")
	v = strings.ReplaceAll(v, "_", "-")
	if !localeTag.MatchString(v) {
		return ""
	}
	return v
}

// AppShellHeader marks the app's own page (index.html): sw.js caches only a
// page with it as the shell it opens offline, not a sign-in or other page.
const AppShellHeader = "X-Dash-App-Shell"

// pages are the HTML files stamped with the version and branding, by path.
var pages = map[string]string{
	"/":            "index.html",
	"/index.html":  "index.html",
	"/login.html":  "login.html",
	"/invite.html": "invite.html",
	// Planning on its own, for planners (see planner.go).
	"/planning.html": "planning.html",
}

// manifest serves the web app manifest with the product's name, so an
// installed app is called what the deployment is called.
func (s *Server) manifest(w http.ResponseWriter, r *http.Request) {
	b, err := fs.ReadFile(s.Static, "manifest.webmanifest")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err == nil {
		name := s.Brand.WithDefaults().Name
		m["name"], m["short_name"] = name, name
		var out bytes.Buffer
		enc := json.NewEncoder(&out)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if enc.Encode(m) == nil {
			b = out.Bytes()
		}
	}
	w.Header().Set("Content-Type", "application/manifest+json")
	http.ServeContent(w, r, "manifest.webmanifest", time.Time{}, bytes.NewReader(b))
}

// static serves the frontend. Everything is revalidated on every load
// (no-cache), index.html gets the build version stamped in, and text files
// go gzipped (serveGzip).
func (s *Server) static() http.Handler {
	files := http.FileServerFS(s.Static)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
		// The app's own paths (a view, a task, a card: see applink) are
		// the app's page, which reads the path.
		app := r.URL.Path == "/" || r.URL.Path == "/index.html" || applink.Is(r.URL.Path)
		// A planner uses Planning only: the app's page sends them to
		// theirs, with the card a link opens.
		if app && planner(r) {
			to := "/planning.html"
			if id, ok := applink.CardID(r.URL.Path); ok {
				to += "?" + url.Values{"card": {id}}.Encode()
			}
			http.Redirect(w, r, to, http.StatusFound)
			return
		}
		name, ok := pages[r.URL.Path]
		if !ok && app {
			name, ok = "index.html", true
		}
		if ok {
			b, err := fs.ReadFile(s.Static, name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			b = bytes.ReplaceAll(b, []byte("{{DASH_VERSION}}"), []byte(s.version()))
			b = bytes.ReplaceAll(b, []byte("{{DASH_RELEASE}}"), []byte(buildinfo.Version))
			b = bytes.ReplaceAll(b, []byte("{{DASH_TIME_LOCALE}}"), []byte(timeLocale()))
			b = s.Brand.WithDefaults().Page(b)
			// No ETag: the branding can change without the files changing.
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if name == "index.html" {
				// The service worker caches only this page as the app's shell.
				w.Header().Set(AppShellHeader, "1")
			}
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(b))
			return
		}
		if r.URL.Path == "/manifest.webmanifest" {
			s.manifest(w, r)
			return
		}
		if r.URL.Path == "/sw.js" {
			w.Header().Set("Service-Worker-Allowed", "/")
		}
		// Any change to the frontend changes the version, so it validates
		// every file: a revalidation is a 304, not the whole (large) bundle.
		w.Header().Set("ETag", `"`+s.version()+`"`)
		// Text goes gzipped to a browser that takes it (the Dive view's
		// Three.js is 750 KB plain, under 200 KB gzipped).
		if s.serveGzip(w, r) {
			return
		}
		files.ServeHTTP(w, r)
	})
}

// gzipTypes are the static files worth compressing, by extension: text.
// Images and fonts are compressed already.
var gzipTypes = map[string]bool{".js": true, ".mjs": true, ".css": true, ".html": true, ".json": true, ".svg": true, ".txt": true, ".map": true}

// gzipMin is the size under which a file isn't worth compressing.
const gzipMin = 1024

// serveGzip answers r with the gzip of the static file it asks for when the
// browser accepts gzip and the file is text, and reports whether it did. A
// Range request gets the plain file. The file's ETag (already set) gets a
// suffix, so a cache never takes one encoding for the other.
func (s *Server) serveGzip(w http.ResponseWriter, r *http.Request) bool {
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if !gzipTypes[path.Ext(name)] {
		return false
	}
	w.Header().Add("Vary", "Accept-Encoding")
	if r.Header.Get("Range") != "" || !acceptsGzip(r.Header.Values("Accept-Encoding")) {
		return false
	}
	f := s.gzipFile(name)
	if f.gz == nil {
		return false
	}
	h := w.Header()
	h.Set("Content-Encoding", "gzip")
	h.Set("ETag", `"`+s.version()+`-gzip"`)
	// Set the type: ServeContent would otherwise sniff the gzip bytes for a
	// type the extension doesn't name (.txt, .map), and get application/x-gzip.
	h.Set("Content-Type", f.ctype)
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(f.gz))
	return true
}

// gzEntry is a static file's gzip and its plain content's type.
type gzEntry struct {
	gz    []byte
	ctype string
}

// gzipFile is the gzip of static file name, with gz nil when it is missing, a
// folder, too small or doesn't get smaller. Only real files are cached, so
// requests for made-up paths can't grow the cache.
func (s *Server) gzipFile(name string) gzEntry {
	if v, ok := s.gzipped.Load(name); ok {
		return v.(gzEntry)
	}
	b, err := fs.ReadFile(s.Static, name)
	if err != nil {
		return gzEntry{}
	}
	var out gzEntry
	if len(b) >= gzipMin {
		var buf bytes.Buffer
		zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
		_, _ = zw.Write(b)
		if zw.Close() == nil && buf.Len() < len(b) {
			out.gz = buf.Bytes()
			// As ServeContent would for the plain file: by extension, else
			// sniffed from the plain bytes.
			out.ctype = mime.TypeByExtension(path.Ext(name))
			if out.ctype == "" {
				out.ctype = http.DetectContentType(b)
			}
		}
	}
	v, _ := s.gzipped.LoadOrStore(name, out)
	return v.(gzEntry)
}

// acceptsGzip reports whether Accept-Encoding values vs allow gzip: named,
// or covered by "*", with a q above 0.
func acceptsGzip(vs []string) bool {
	gzipQ, starQ := -1.0, -1.0
	for _, v := range vs {
		for _, part := range strings.Split(v, ",") {
			coding, params, _ := strings.Cut(part, ";")
			q := 1.0
			if k, val, ok := strings.Cut(strings.TrimSpace(params), "="); ok && strings.EqualFold(strings.TrimSpace(k), "q") {
				f, err := strconv.ParseFloat(strings.TrimSpace(val), 64)
				if err != nil {
					continue
				}
				q = f
			}
			switch strings.ToLower(strings.TrimSpace(coding)) {
			case "gzip", "x-gzip":
				gzipQ = q
			case "*":
				starQ = q
			}
		}
	}
	if gzipQ >= 0 {
		return gzipQ > 0
	}
	return starQ > 0
}
