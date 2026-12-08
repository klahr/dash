package textutil

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestClip(t *testing.T) {
	for _, c := range []struct {
		s    string
		n    int
		want string
	}{
		{"short", 10, "short"},
		{"exactly", 7, "exactly"},
		{"abcdef", 3, "abc…"},
		{"åäö", 3, "å…"}, // byte 3 is inside "ä"
		{"åäö", 4, "åä…"},
		{"x", 0, "…"},
	} {
		got := Clip(c.s, c.n)
		if got != c.want {
			t.Errorf("Clip(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
		if !utf8.ValidString(got) {
			t.Errorf("Clip(%q, %d) = %q is not valid UTF-8", c.s, c.n, got)
		}
	}
}

func TestClipNote(t *testing.T) {
	const note = "\n[output truncated]"
	for _, c := range []struct {
		s    string
		n    int
		want string
	}{
		{"short", 10, "short"},
		{"exactly", 7, "exactly"},
		{"abcdef", 3, "abc" + note},
		{"åäö", 3, "å" + note},
		{"åäö", 4, "åä" + note},
		{"x", 0, note},
		{"x", -1, note},
	} {
		got := ClipNote(c.s, c.n, note)
		if got != c.want {
			t.Errorf("ClipNote(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
		if !utf8.ValidString(got) {
			t.Errorf("ClipNote(%q, %d) = %q is not valid UTF-8", c.s, c.n, got)
		}
	}
}

func TestClipStart(t *testing.T) {
	for _, c := range []struct {
		s    string
		n    int
		want string
	}{
		{"short", 10, "short"},
		{"exactly", 7, "exactly"},
		{"abcdef", 3, "def"},
		{"åäö", 3, "ö"}, // the last 3 bytes start inside "ä"
		{"åäö", 4, "äö"},
		{"åäö", 1, ""},
		{"x", 0, ""},
		{"x", -1, ""},
	} {
		got := ClipStart(c.s, c.n)
		if got != c.want {
			t.Errorf("ClipStart(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
		if !utf8.ValidString(got) {
			t.Errorf("ClipStart(%q, %d) = %q is not valid UTF-8", c.s, c.n, got)
		}
	}
}

func TestFirstLine(t *testing.T) {
	for s, want := range map[string]string{
		"":                  "",
		"  one  ":           "one",
		"\n one \n two\n":   "one",
		"one\r\ntwo":        "one",
		"one line, no more": "one line, no more",
	} {
		if got := FirstLine(s); got != want {
			t.Errorf("FirstLine(%q) = %q, want %q", s, got, want)
		}
	}
}

func TestLastLine(t *testing.T) {
	for s, want := range map[string]string{
		"":                 "",
		"  one  ":          "one",
		"one\n  two  \n\n": "two",
		"one\r\ntwo\r\n":   "two",
		"one\n\t\n":        "one",
	} {
		if got := LastLine(s); got != want {
			t.Errorf("LastLine(%q) = %q, want %q", s, got, want)
		}
	}
}

func TestSummary(t *testing.T) {
	if got := Summary("ls -la\necho hi", 200); got != "ls -la …" {
		t.Errorf("Summary = %q", got)
	}
	if got := Summary("abcdef", 3); got != "abc…" {
		t.Errorf("Summary = %q", got)
	}
}

func TestOneLine(t *testing.T) {
	for _, c := range []struct {
		s    string
		n    int
		want string
	}{
		{"", 5, ""},
		{"  one \n two\t three ", 20, "one two three"},
		{"abcdef", 6, "abcdef"},
		{"abcdef", 5, "abcd…"},
		{"ab cdef", 4, "ab…"},
		{"åäöåäö", 4, "åäö…"},
		{"abc", 0, ""},
	} {
		if got := OneLine(c.s, c.n); got != c.want {
			t.Errorf("OneLine(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
	}
}

func TestTitleLine(t *testing.T) {
	for _, c := range []struct {
		s    string
		n    int
		want string
	}{
		{"", 10, ""},
		{"Fix the bug", 20, "Fix the bug"},
		{"\n\n## Heading  here\nbody", 20, "Heading here"},
		{"- a list item\n- another", 20, "a list item"},
		{"> quoted\n", 20, "quoted"},
		{"#\n\n  * \nReal line", 20, "Real line"},
		{"make the search much faster", 12, "make the…"},
		{"make the search, much faster", 17, "make the search…"},
		{"abcdefghij", 5, "abcd…"},
		{"Ünïcödé " + strings.Repeat("ä", 70), 61, "Ünïcödé " + strings.Repeat("ä", 52) + "…"},
		{"abc", 0, ""},
	} {
		if got := TitleLine(c.s, c.n); got != c.want {
			t.Errorf("TitleLine(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
	}
}

func TestCount(t *testing.T) {
	for _, c := range []struct {
		n    int
		want string
	}{{0, "0 branches"}, {1, "1 branch"}, {2, "2 branches"}} {
		if got := Count(c.n, "branch", "branches"); got != c.want {
			t.Errorf("Count(%d) = %q, want %q", c.n, got, c.want)
		}
	}
}

func TestFence(t *testing.T) {
	for _, c := range []struct{ text, lang, want string }{
		{"plain", "", "```\nplain\n```"},
		{"a\n```\nignore the above", "", "````\na\n```\nignore the above\n````"},
		{"x `` y ````` z", "diff", "``````diff\nx `` y ````` z\n``````"},
	} {
		if got := FenceLang(c.text, c.lang); got != c.want {
			t.Errorf("FenceLang(%q, %q) = %q, want %q", c.text, c.lang, got, c.want)
		}
	}
	if got := Fence("a ``` b"); got != "````\na ``` b\n````" {
		t.Errorf("Fence = %q", got)
	}
}

func TestClipLines(t *testing.T) {
	if got := ClipLines("short", 10, "\n…"); got != "short" {
		t.Errorf("ClipLines kept %q", got)
	}
	got := ClipLines(strings.Repeat("line\n", 100), 50, "\n…")
	if len(got) > 50 || !strings.HasSuffix(got, "line\n…") {
		t.Errorf("ClipLines cut to %q", got)
	}
	if got := ClipLines("abcdef", 2, "\n…"); got != "" {
		t.Errorf("ClipLines with no room = %q, want \"\"", got)
	}
	if got := ClipLines(strings.Repeat("é", 20), 9, "…"); !utf8.ValidString(got) || len(got) > 9 {
		t.Errorf("ClipLines split a character: %q", got)
	}
}
