package web

import (
	"os/exec"
	"path/filepath"
	"testing"
)

// TestJS runs all the web client's Node tests (*_test.mjs here), which cover
// the parts of it kept free of the DOM, such as the PROJECTS list's groups,
// the Board's groups of tasks, the History graph's lanes and its commit
// pane's selection, and the check that
// every name a script uses is declared, imported or a global
// (importcheck_test.mjs). It is skipped where Node isn't installed.
func TestJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	// Every file, not a list to keep up to date, so a new one can't be missed.
	files, err := filepath.Glob("*_test.mjs")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no *_test.mjs files found")
	}
	out, err := exec.Command(node, append([]string{"--test"}, files...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("node --test: %v\n%s", err, out)
	}
}
