package model

import (
	"fmt"
	"strings"
	"time"
)

// Hardware is what a runner reports about its computer when it connects:
// CPU cores, total memory and GPUs. A runner too old to report it has none
// (nil), and gets none of the labels HardwareLabels gives.
type Hardware struct {
	Cores    int    `json:"cores,omitempty"`
	MemBytes uint64 `json:"mem_bytes,omitempty"`
	GPUs     []GPU  `json:"gpus,omitempty"`
}

// GPU is one graphics card or chip a runner found: its model name, its
// vendor ("nvidia", "apple", "amd", "intel" or "" when not known) and, when
// the runner could tell, its memory in MiB.
type GPU struct {
	Name   string `json:"name"`
	Vendor string `json:"vendor,omitempty"`
	MemMiB int    `json:"mem_mib,omitempty"`
}

// MaxGPUs caps the GPUs a runner's report keeps.
const MaxGPUs = 16

// LabelGPU is the label of a runner with any GPU.
const LabelGPU = "gpu"

// cpuBuckets are the core counts a runner gets a "cpu:N+" label for, each
// it has at least.
var cpuBuckets = []int{8, 16, 32, 64}

// HardwareLabels are the labels a runner with hardware h has without being
// given them: "gpu" with any GPU, "gpu:<vendor>" for each GPU vendor it
// knows, and "cpu:8+", "cpu:16+", "cpu:32+", "cpu:64+" for as many cores as
// it has at least. Labels are plain strings: a project or task that wants
// 16 cores or more asks for "cpu:16+". Nil h has none.
func HardwareLabels(h *Hardware) []string {
	out := []string{}
	if h == nil {
		return out
	}
	if len(h.GPUs) > 0 {
		out = append(out, LabelGPU)
		for _, g := range h.GPUs {
			if g.Vendor != "" && !HasLabel(out, LabelGPU+":"+g.Vendor) {
				out = append(out, LabelGPU+":"+g.Vendor)
			}
		}
	}
	for _, n := range cpuBuckets {
		if h.Cores >= n {
			out = append(out, fmt.Sprintf("cpu:%d+", n))
		}
	}
	return out
}

// GPUVendor guesses a GPU's vendor from its model name ("" when it can't).
func GPUVendor(name string) string {
	n := strings.ToLower(name)
	switch {
	case strings.Contains(n, "nvidia"), strings.Contains(n, "geforce"), strings.Contains(n, "quadro"), strings.Contains(n, "tesla"):
		return "nvidia"
	case strings.Contains(n, "apple"):
		return "apple"
	case strings.Contains(n, "amd"), strings.Contains(n, "radeon"), strings.Contains(n, "ati "):
		return "amd"
	case strings.Contains(n, "intel"):
		return "intel"
	}
	return ""
}

// CleanHardware tidies a runner's report of its hardware: no negative
// counts, GPU names trimmed and short, at most MaxGPUs, each with a vendor
// of letters only. Nil stays nil.
func CleanHardware(h *Hardware) *Hardware {
	if h == nil {
		return nil
	}
	out := &Hardware{Cores: max(0, min(h.Cores, 4096)), MemBytes: h.MemBytes}
	for _, g := range h.GPUs {
		if len(out.GPUs) == MaxGPUs {
			break
		}
		name := strings.Join(strings.Fields(g.Name), " ")
		if len(name) > 80 {
			name = name[:80]
		}
		if name == "" {
			continue
		}
		vendor := strings.ToLower(g.Vendor)
		if vendor == "" || strings.ContainsFunc(vendor, func(r rune) bool { return r < 'a' || r > 'z' }) || len(vendor) > 16 {
			vendor = GPUVendor(name)
		}
		out.GPUs = append(out.GPUs, GPU{Name: name, Vendor: vendor, MemMiB: max(0, g.MemMiB)})
	}
	return out
}

// DefaultPreferWait is how long a task with Prefers labels waits for a free
// runner that has them, when neither it nor its project says
// (Project.PreferWait, Todo.PreferWait).
const DefaultPreferWait = 15 * time.Minute

// MaxPreferWaitMinutes bounds Project.PreferWait and Todo.PreferWait.
const MaxPreferWaitMinutes = 7 * 24 * 60

// PreferWaitFor is how long task t of project p waits for a free runner
// with its Prefers labels before it runs on any runner that may take it:
// its own PreferWait, else its project's, else DefaultPreferWait.
func PreferWaitFor(p Project, t Todo) time.Duration {
	switch {
	case t.PreferWait > 0:
		return time.Duration(t.PreferWait) * time.Minute
	case p.PreferWait > 0:
		return time.Duration(p.PreferWait) * time.Minute
	}
	return DefaultPreferWait
}

// WaitText is d for a message: "15 min", "2 h", "1 h 30 min".
func WaitText(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	switch {
	case m < 60:
		return fmt.Sprintf("%d min", max(m, 1))
	case m%60 == 0:
		return fmt.Sprintf("%d h", m/60)
	}
	return fmt.Sprintf("%d h %d min", m/60, m%60)
}
