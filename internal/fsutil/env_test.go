package fsutil

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseEnv(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 100<<10) // over bufio's 64 KiB default
	in := "# comment\n\nexport A=one\nB = \"two words\"\nC='three'\nD=\"mixed'\nLONG=" + long + "\n"
	got, err := ParseEnv(strings.NewReader(in), false)
	if err != nil {
		t.Fatal(err)
	}
	want := [][2]string{{"A", "one"}, {"B", "two words"}, {"C", "three"}, {"D", "\"mixed'"}, {"LONG", long}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}

	bad := "A=1\nnot a pair\n1B=2\nC=3\n"
	if _, err := ParseEnv(strings.NewReader(bad), false); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("bad line: err = %v, want line 2", err)
	}
	got, err = ParseEnv(strings.NewReader(bad), true)
	if err != nil {
		t.Fatal(err)
	}
	if want := [][2]string{{"A", "1"}, {"C", "3"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("skipBad: got %q, want %q", got, want)
	}
}

func TestValidEnvKey(t *testing.T) {
	t.Parallel()
	for k, want := range map[string]bool{"A": true, "_a1": true, "": false, "1A": false, "A-B": false, "A B": false} {
		if got := ValidEnvKey(k); got != want {
			t.Errorf("ValidEnvKey(%q) = %v, want %v", k, got, want)
		}
	}
}
