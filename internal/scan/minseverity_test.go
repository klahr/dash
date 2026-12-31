package scan

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/klahr/dash/internal/model"
)

const allSeverities = `{"findings": [
	{"title":"C","type":"bug","severity":"critical","file":"main.go","fingerprint":"c"},
	{"title":"H","type":"bug","severity":"High","file":"main.go","fingerprint":"h"},
	{"title":"M","type":"bug","severity":"medium","file":"main.go","fingerprint":"m"},
	{"title":"L","type":"bug","severity":"low","file":"main.go","fingerprint":"l"},
	{"title":"I","type":"bug","severity":"info","file":"main.go","fingerprint":"i"},
	{"title":"","severity":"low"}
]}`

func setMin(t *testing.T, fx *fixture, name string, least model.Severity) {
	t.Helper()
	if _, err := fx.st.SetScanMinSeverity(fx.p.ID, name, least); err != nil {
		t.Fatal(err)
	}
}

func readLog(t *testing.T, fx *fixture, r model.ScanRun) string {
	t.Helper()
	b, err := os.ReadFile(fx.runner.LogPath(r.ID))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A minimum severity keeps its own level and what is worse; the rest is
// counted as ignored, apart from the invalid ones.
func TestRunMinSeverity(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		least         model.Severity
		kept, ignored int
		high          int
	}{
		{"", 5, 0, 1},
		{model.SevInfo, 5, 0, 1},
		{model.SevLow, 4, 1, 1},
		{model.SevMedium, 3, 2, 1},
		{model.SevHigh, 2, 3, 1},
		{model.SevCritical, 1, 4, 0},
	} {
		t.Run("least "+string(tc.least), func(t *testing.T) {
			t.Parallel()
			fx := newFixture(t, "sec", "---\nkind: security\n---\nScan.")
			fx.exec.setAnswer(allSeverities)
			if tc.least != "" {
				setMin(t, fx, "sec", tc.least)
			}
			r := fx.run(t, "sec")
			if r.Status != model.ScanSucceeded || r.Findings != tc.kept || r.Ignored != tc.ignored || r.Invalid != 1 || r.MinSeverity != tc.least ||
				r.Counts != (model.UpsertCounts{New: tc.kept}) || len(r.NewTasks) != tc.kept || r.Critical != 1 || r.High != tc.high {
				t.Fatalf("run: %+v", r)
			}
			drafts := findingDrafts(fx.st, fx.p.ID)
			if len(drafts) != tc.kept {
				t.Fatalf("%d drafts, want %d", len(drafts), tc.kept)
			}
			for _, d := range drafts {
				if tc.least != "" && d.Finding.Severity().Rank() > tc.least.Rank() {
					t.Errorf("a %s finding was kept", d.Finding.Severity())
				}
			}
			if log := readLog(t, fx, r); strings.Contains(log, "ignored") != (tc.ignored > 0) {
				t.Errorf("log:\n%s", log)
			}
		})
	}
}

// An ignored finding a draft already has leaves that draft as it is, and a
// run whose findings were all ignored says so.
func TestRunAllIgnoredLeavesDrafts(t *testing.T) {
	t.Parallel()

	fx := newFixture(t, "sec", "---\nkind: security\n---\nScan.")
	fx.exec.setAnswer(`{"findings": [{"title":"Old","type":"bug","severity":"low","file":"main.go","line":1,"fingerprint":"x"}]}`)
	first := fx.run(t, "sec")
	before := fx.st.ListTodos(fx.p.ID)
	setMin(t, fx, "sec", model.SevMedium)
	fx.exec.setAnswer(`{"findings": [
		{"title":"Reworded","type":"bug","severity":"low","file":"main.go","line":9,"fingerprint":"x"},
		{"title":"Other","type":"bug","severity":"info","file":"main.go","fingerprint":"y"}
	]}`)
	r := fx.run(t, "sec")
	if r.Status != model.ScanSucceeded || r.Findings != 0 || r.Ignored != 2 || r.Counts != (model.UpsertCounts{}) || len(r.NewTasks) != 0 {
		t.Fatalf("run: %+v", r)
	}
	if after := fx.st.ListTodos(fx.p.ID); !reflect.DeepEqual(before, after) {
		t.Fatalf("tasks changed:\n%+v\n%+v", before, after)
	}
	if log := readLog(t, fx, r); !strings.Contains(log, "2 below medium ignored") {
		t.Fatalf("log:\n%s", log)
	}
	// Changing the setting later doesn't rewrite the runs.
	setMin(t, fx, "sec", "")
	if got, _ := fx.st.GetScanRun(r.ID); got.MinSeverity != model.SevMedium {
		t.Fatalf("the run's level: %q", got.MinSeverity)
	}
	if got, _ := fx.st.GetScanRun(first.ID); got.MinSeverity != "" || got.Ignored != 0 {
		t.Fatalf("first run: %+v", got)
	}
}

// A digest scan's findings follow the setting; its digest is kept.
func TestDigestMinSeverity(t *testing.T) {
	t.Parallel()

	fx := newFixture(t, "digest", digestTemplate)
	setMin(t, fx, "digest", model.SevHigh)
	fx.exec.setAnswer(`{"digest": {"headline": ["One"], "text": "Text."}, "findings": [{"title":"M","type":"bug","severity":"medium","file":"main.go","fingerprint":"m"}]}`)
	r := fx.run(t, "digest")
	if r.Status != model.ScanSucceeded || r.Findings != 0 || r.Ignored != 1 || r.Digest == nil || r.Digest.Text != "Text." {
		t.Fatalf("run: %+v", r)
	}
}

// Changing the minimum severity while a scheduled run is due doesn't skip it.
func TestMinSeverityKeepsDueRun(t *testing.T) {
	t.Parallel()

	fx, s, c := schedFixture(t, "---\nschedule: 0 6 * * *\n---\nGo.")
	enable(t, fx, "nightly")
	c.t = at("2026-11-08 06:01")
	setMin(t, fx, "nightly", model.SevHigh)
	if got := s.Tick(); len(got) != 1 {
		t.Fatalf("%d runs started, want the due one", len(got))
	}
	fx.runner.Wait()
}
