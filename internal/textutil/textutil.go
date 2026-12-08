// Package textutil shortens text for logs, prompts and commit subjects
// without splitting a UTF-8 character.
package textutil

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// Clip is s cut to at most n bytes, at a character boundary, with "…"
// added when anything was cut.
func Clip(s string, n int) string {
	return ClipNote(s, n, "…")
}

// ClipNote is s cut to at most n bytes, at a character boundary, with note
// added when anything was cut.
func ClipNote(s string, n int, note string) string {
	if len(s) <= n {
		return s
	}
	if n < 0 {
		n = 0
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + note
}

// ClipStart is the end of s, at most n bytes of it, starting at a
// character boundary: s with its start cut when it is longer than n. It
// adds no marker; len(s)-len(ClipStart(s, n)) is how many bytes were cut.
func ClipStart(s string, n int) string {
	if len(s) <= n {
		return s
	}
	if n < 0 {
		n = 0
	}
	i := len(s) - n
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return s[i:]
}

// ClipLines is s cut to at most n bytes, with note added, when it is longer:
// cut at its last newline when that keeps more than half of n, and never
// inside a UTF-8 character. When n leaves no room beside note it is "".
func ClipLines(s string, n int, note string) string {
	if len(s) <= n {
		return s
	}
	if n <= len(note) {
		return ""
	}
	s = s[:n-len(note)]
	if i := strings.LastIndexByte(s, '\n'); i > n/2 {
		s = s[:i]
	}
	return strings.ToValidUTF8(s, "") + note
}

// FirstLine is s's first line: s trimmed, cut at its first newline, and
// trimmed again.
func FirstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(s)
}

// LastLine is s's last line that says something: s trimmed, cut after its
// last newline, and trimmed again.
func LastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return strings.TrimSpace(s)
}

// Summary is s's first line, with " …" when more lines follow, clipped to n
// bytes: a one-line preview of s for a log.
func Summary(s string, n int) string {
	line := FirstLine(s)
	if strings.Contains(strings.TrimSpace(s), "\n") {
		line += " …"
	}
	return Clip(line, n)
}

// OneLine is s with its runs of whitespace, newlines included, collapsed to
// single spaces, clipped so that it, with "…" added when anything was cut,
// is at most n characters long.
func OneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	if n < 1 {
		return ""
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}

// Fence wraps text in a Markdown code fence longer than any run of
// backticks in it, so nothing in it can close the fence early.
func Fence(text string) string {
	return FenceLang(text, "")
}

// FenceLang is Fence with lang, such as "diff", as the fence's info string.
func FenceLang(text, lang string) string {
	n, run := 3, 0
	for _, c := range text {
		if c == '`' {
			run++
			n = max(n, run+1)
		} else {
			run = 0
		}
	}
	f := strings.Repeat("`", n)
	return f + lang + "\n" + text + "\n" + f
}

// Count is n followed by one or many, as n calls for: "1 commit",
// "3 commits". Taking many explicitly covers plurals like "branches".
func Count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

// TitleLine is a title made from Markdown text s: its first line that says
// something, without heading, quote or list marks, on one line, and cut at a
// word (or, with no word break past the middle, mid-word) so that it, with
// "…" added when anything was cut, is at most n characters long.
func TitleLine(s string, n int) string {
	var line string
	for l := range strings.SplitSeq(s, "\n") {
		if l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "#>*-+ ")); l != "" {
			line = strings.Join(strings.Fields(l), " ")
			break
		}
	}
	if utf8.RuneCountInString(line) <= n {
		return line
	}
	if n < 1 {
		return ""
	}
	r := []rune(line)[:n-1]
	if i := lastSpace(r); i > (n-1)/2 {
		r = r[:i]
	}
	return strings.TrimRight(string(r), " ,.;:") + "…"
}

// lastSpace is the index of r's last space, or -1.
func lastSpace(r []rune) int {
	for i := len(r) - 1; i >= 0; i-- {
		if r[i] == ' ' {
			return i
		}
	}
	return -1
}

// ShellQuote quotes s as one POSIX shell word: as it is when it holds only
// characters no shell treats specially, else in single quotes.
func ShellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./:=@%+,", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
