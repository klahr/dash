package main

import (
	"fmt"
	"strings"
	"testing"
)

// A failed end-to-end test's process log counts a poll's repeated request
// lines and keeps only its start and end.
func TestClipLog(t *testing.T) {
	t.Parallel()

	var log strings.Builder
	log.WriteString("time=1 level=INFO msg=\"dash listening\"\n")
	for i := range 1000 {
		fmt.Fprintf(&log, "time=%d level=INFO msg=http method=GET path=/api/todos/x status=200 dur=%dms\n", i, i%7)
	}
	log.WriteString("time=2 level=INFO msg=http method=GET path=/api/todos/x status=500 dur=1ms\n")
	got := clipLog(log.String())
	want := strings.Join([]string{
		"time=1 level=INFO msg=\"dash listening\"",
		"time=0 level=INFO msg=http method=GET path=/api/todos/x status=200 dur=0ms",
		"… the line above 999 more times",
		"time=2 level=INFO msg=http method=GET path=/api/todos/x status=500 dur=1ms",
	}, "\n")
	if got != want {
		t.Fatalf("clipLog:\n%s\nwant:\n%s", got, want)
	}

	var long strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&long, "line %d\n", i)
	}
	lines := strings.Split(clipLog(long.String()), "\n")
	if len(lines) != 261 || lines[0] != "line 0" || lines[60] != "… 740 lines left out …" || lines[260] != "line 999" {
		t.Fatalf("clipLog of a long log: %d lines, %q … %q … %q", len(lines), lines[0], lines[60], lines[len(lines)-1])
	}
}
