package model

import (
	"slices"
	"testing"
	"time"
)

func TestHardwareLabels(t *testing.T) {
	cases := []struct {
		hw   *Hardware
		want []string
	}{
		{nil, []string{}},
		{&Hardware{Cores: 4}, []string{}},
		{&Hardware{Cores: 8}, []string{"cpu:8+"}},
		{&Hardware{Cores: 24, GPUs: []GPU{{Name: "Apple M2 Max", Vendor: "apple"}}}, []string{"gpu", "gpu:apple", "cpu:8+", "cpu:16+"}},
		{&Hardware{Cores: 64, GPUs: []GPU{{Name: "A", Vendor: "nvidia"}, {Name: "B", Vendor: "nvidia"}, {Name: "C"}}},
			[]string{"gpu", "gpu:nvidia", "cpu:8+", "cpu:16+", "cpu:32+", "cpu:64+"}},
	}
	for _, c := range cases {
		if got := HardwareLabels(c.hw); !slices.Equal(got, c.want) {
			t.Errorf("HardwareLabels(%+v) = %v, want %v", c.hw, got, c.want)
		}
	}
}

func TestCleanHardware(t *testing.T) {
	h := CleanHardware(&Hardware{Cores: -2, GPUs: []GPU{{Name: "  AMD   Radeon Pro "}, {Name: ""}, {Name: "x", Vendor: "<b>"}}})
	if h.Cores != 0 || len(h.GPUs) != 2 || h.GPUs[0].Name != "AMD Radeon Pro" || h.GPUs[0].Vendor != "amd" || h.GPUs[1].Vendor != "" {
		t.Errorf("CleanHardware = %+v", h)
	}
}

func TestPreferWaitFor(t *testing.T) {
	if d := PreferWaitFor(Project{}, Todo{}); d != DefaultPreferWait {
		t.Errorf("default: %v", d)
	}
	if d := PreferWaitFor(Project{PreferWait: 60}, Todo{}); d != time.Hour {
		t.Errorf("project's: %v", d)
	}
	if d := PreferWaitFor(Project{PreferWait: 60}, Todo{PreferWait: 5}); d != 5*time.Minute {
		t.Errorf("task's: %v", d)
	}
	for d, want := range map[time.Duration]string{15 * time.Minute: "15 min", time.Hour: "1 h", 90 * time.Minute: "1 h 30 min"} {
		if got := WaitText(d); got != want {
			t.Errorf("WaitText(%v) = %q, want %q", d, got, want)
		}
	}
}
