package memlimit

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for _, c := range []struct {
		in   string
		want Spec
	}{
		{"", Spec{Percent: 75}},
		{"75%", Spec{Percent: 75}},
		{" 50 % ", Spec{Percent: 50}},
		{"100%", Spec{Percent: 100}},
		{"48G", Spec{Bytes: 48 << 30}},
		{"48GB", Spec{Bytes: 48 << 30}},
		{"48GiB", Spec{Bytes: 48 << 30}},
		{"1.5g", Spec{Bytes: 3 << 29}},
		{"512M", Spec{Bytes: 512 << 20}},
		{"1T", Spec{Bytes: 1 << 40}},
		{"off", Spec{}},
		{"OFF", Spec{}},
		{"none", Spec{}},
		{"0", Spec{}},
	} {
		got, err := Parse(c.in)
		if err != nil || got != c.want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v", c.in, got, err, c.want)
		}
	}
	for _, in := range []string{"0%", "101%", "-5%", "abc%", "48", "48X", "G", "100M", "-1G"} {
		if got, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) = %+v, want an error", in, got)
		}
	}
}

func TestSpecOf(t *testing.T) {
	const total = 62 << 30
	if got := (Spec{Percent: 75}).Of(total); got != total*3/4 {
		t.Errorf("75%% of 62 GB = %d", got)
	}
	if got := (Spec{Bytes: 8 << 30}).Of(total); got != 8<<30 {
		t.Errorf("8G of 62 GB = %d", got)
	}
	if got := (Spec{Percent: 75}).Of(0); got != 0 {
		t.Errorf("a share of unknown RAM = %d, want 0", got)
	}
	if !(Spec{}).Off() || (Spec{Percent: 1}).Off() {
		t.Error("Off")
	}
}

func TestFormatBytes(t *testing.T) {
	for b, want := range map[uint64]string{
		512 << 20:        "512 MB",
		1 << 30:          "1 GB",
		62 << 30 * 3 / 4: "46.5 GB",
		48 << 30:         "48 GB",
	} {
		if got := FormatBytes(b); got != want {
			t.Errorf("FormatBytes(%d) = %q, want %q", b, got, want)
		}
	}
}

func TestReason(t *testing.T) {
	r := Reason(62 << 30 * 3 / 4)
	if !strings.HasPrefix(r, "killed: out of memory, limit 46.5 GB") {
		t.Errorf("Reason = %q", r)
	}
}

func TestOOMCount(t *testing.T) {
	events := "low 0\nhigh 0\nmax 12\noom 3\noom_kill 1\noom_group_kill 1\n"
	if got := oomCount([]byte(events)); got != 2 {
		t.Errorf("oomCount = %d, want 2", got)
	}
	if got := oomCount([]byte("low 0\nhigh 0\nmax 0\noom 0\noom_kill 0\n")); got != 0 {
		t.Errorf("oomCount of none = %d", got)
	}
}

// A nil Group (the limit is off) does nothing and reports no OOM.
func TestNilGroup(t *testing.T) {
	var g *Group
	g.Contain(nil)
	g.Close()
	if g.OOMKilled() || g.Err() != nil || g.Limit() != 0 {
		t.Error("a nil group reports something")
	}
	if New("task") != nil {
		t.Error("New without Setup made a group")
	}
}
