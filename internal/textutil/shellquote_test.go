package textutil

import (
	"os/exec"
	"testing"
)

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"https://dash.example.com": "https://dash.example.com",
		"ABCD-EFGH":                "ABCD-EFGH",
		"":                         "''",
		"a b":                      "'a b'",
		"it's":                     `'it'\''s'`,
		"$(rm -rf ~)":              "'$(rm -rf ~)'",
		"`x`;y":                    "'`x`;y'",
	} {
		if got := ShellQuote(in); got != want {
			t.Errorf("ShellQuote(%q) = %s, want %s", in, got, want)
		}
		// And the shell reads it back as the same word.
		if _, err := exec.LookPath("sh"); err != nil {
			continue // a plain Windows has none
		}
		out, err := exec.Command("sh", "-c", "printf '%s' "+ShellQuote(in)).Output()
		if err != nil || string(out) != in {
			t.Errorf("sh read %s as %q (%v), want %q", ShellQuote(in), out, err, in)
		}
	}
}
