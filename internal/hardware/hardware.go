// Package hardware finds what a runner's computer has: CPU cores, total
// memory and GPUs. The runner tells its hub when it connects
// (tunnel.Client.Hardware), and the hub gives it labels from them
// (model.HardwareLabels). Nothing here ever fails: what can't be found is
// left out.
package hardware

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/klahr/dash/internal/model"
)

// timeout bounds each command Detect runs (nvidia-smi, system_profiler).
const timeout = 10 * time.Second

// Detect finds this computer's hardware.
func Detect(ctx context.Context) *model.Hardware {
	hw := &model.Hardware{Cores: runtime.NumCPU(), MemBytes: memory(ctx)}
	switch runtime.GOOS {
	case "darwin":
		hw.GPUs = macGPUs(output(ctx, "system_profiler", "-json", "SPDisplaysDataType"))
	case "linux", "windows":
		hw.GPUs = nvidiaGPUs(output(ctx, "nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader,nounits"))
	}
	return model.CleanHardware(hw)
}

// output is what command name prints, or nil when it isn't there or fails.
func output(ctx context.Context, name string, args ...string) []byte {
	if _, err := exec.LookPath(name); err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return nil
	}
	return out
}

// memory is the computer's total memory in bytes (0: not known).
func memory(ctx context.Context) uint64 {
	switch runtime.GOOS {
	case "linux":
		b, err := os.ReadFile("/proc/meminfo")
		if err != nil {
			return 0
		}
		return memInfo(b)
	case "darwin", "freebsd":
		n, _ := strconv.ParseUint(strings.TrimSpace(string(output(ctx, "sysctl", "-n", "hw.memsize"))), 10, 64)
		if n == 0 && runtime.GOOS == "freebsd" {
			n, _ = strconv.ParseUint(strings.TrimSpace(string(output(ctx, "sysctl", "-n", "hw.physmem"))), 10, 64)
		}
		return n
	case "windows":
		out := output(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", "(Get-CimInstance Win32_ComputerSystem).TotalPhysicalMemory")
		n, _ := strconv.ParseUint(strings.TrimSpace(string(out)), 10, 64)
		return n
	}
	return 0
}

// memInfo is MemTotal in /proc/meminfo's text b, in bytes (0: not there).
func memInfo(b []byte) uint64 {
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) >= 2 && f[0] == "MemTotal:" {
			kb, err := strconv.ParseUint(f[1], 10, 64)
			if err != nil {
				return 0
			}
			return kb * 1024
		}
	}
	return 0
}

// nvidiaGPUs are the GPUs in nvidia-smi's CSV out ("name, memory MiB" a
// line).
func nvidiaGPUs(out []byte) []model.GPU {
	var gpus []model.GPU
	for line := range strings.Lines(string(out)) {
		name, mem, _ := strings.Cut(strings.TrimSpace(line), ",")
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		mib, _ := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(mem), "MiB")))
		gpus = append(gpus, model.GPU{Name: name, Vendor: "nvidia", MemMiB: mib})
	}
	return gpus
}

// macGPUs are the GPUs in system_profiler's JSON out for
// SPDisplaysDataType: Apple Silicon's, and AMD's and NVIDIA's cards. An
// Intel Mac's built-in Intel graphics is left out: it is no help for work
// that wants a GPU.
func macGPUs(out []byte) []model.GPU {
	var doc struct {
		Displays []struct {
			Model  string `json:"sppci_model"`
			Vendor string `json:"spdisplays_vendor"`
			VRAM   string `json:"spdisplays_vram"`
			VRAM2  string `json:"_spdisplays_vram"`
		} `json:"SPDisplaysDataType"`
	}
	if json.Unmarshal(out, &doc) != nil {
		return nil
	}
	var gpus []model.GPU
	for _, d := range doc.Displays {
		if d.Model == "" {
			continue
		}
		vendor := model.GPUVendor(d.Model)
		if vendor == "" {
			vendor = model.GPUVendor(strings.TrimPrefix(d.Vendor, "sppci_vendor_"))
		}
		if vendor == "intel" {
			continue
		}
		vram := d.VRAM
		if vram == "" {
			vram = d.VRAM2
		}
		gpus = append(gpus, model.GPU{Name: d.Model, Vendor: vendor, MemMiB: vramMiB(vram)})
	}
	return gpus
}

// vramMiB is system_profiler's "8 GB" or "1536 MB" in MiB (0: not known).
func vramMiB(s string) int {
	f := strings.Fields(s)
	if len(f) != 2 {
		return 0
	}
	n, err := strconv.Atoi(f[0])
	if err != nil {
		return 0
	}
	switch f[1] {
	case "GB":
		return n * 1024
	case "MB":
		return n
	}
	return 0
}
