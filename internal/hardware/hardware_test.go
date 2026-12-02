package hardware

import (
	"context"
	"slices"
	"testing"

	"github.com/klahr/dash/internal/model"
)

func TestNvidiaGPUs(t *testing.T) {
	out := []byte("NVIDIA GeForce RTX 4090, 24564\nNVIDIA A100-SXM4-80GB, 81920 MiB\n\n")
	got := nvidiaGPUs(out)
	want := []model.GPU{{Name: "NVIDIA GeForce RTX 4090", Vendor: "nvidia", MemMiB: 24564}, {Name: "NVIDIA A100-SXM4-80GB", Vendor: "nvidia", MemMiB: 81920}}
	if !slices.Equal(got, want) {
		t.Errorf("nvidiaGPUs = %+v, want %+v", got, want)
	}
	if g := nvidiaGPUs(nil); g != nil {
		t.Errorf("no nvidia-smi: %+v", g)
	}
}

func TestMacGPUs(t *testing.T) {
	appleSilicon := []byte(`{"SPDisplaysDataType":[{"_name":"Apple M2 Pro","sppci_model":"Apple M2 Pro","spdisplays_vendor":"sppci_vendor_Apple","sppci_cores":"19"}]}`)
	if got := macGPUs(appleSilicon); len(got) != 1 || got[0].Vendor != "apple" || got[0].Name != "Apple M2 Pro" {
		t.Errorf("Apple Silicon: %+v", got)
	}
	intelMac := []byte(`{"SPDisplaysDataType":[{"sppci_model":"Intel UHD Graphics 630","spdisplays_vendor":"Intel","_spdisplays_vram":"1536 MB"},
		{"sppci_model":"AMD Radeon Pro 5500M","spdisplays_vendor":"sppci_vendor_amd","spdisplays_vram":"8 GB"}]}`)
	got := macGPUs(intelMac)
	if len(got) != 1 || got[0].Vendor != "amd" || got[0].MemMiB != 8192 {
		t.Errorf("Intel Mac with a Radeon: %+v, want the Radeon alone", got)
	}
	if g := macGPUs([]byte("not json")); g != nil {
		t.Errorf("junk: %+v", g)
	}
}

func TestMemInfo(t *testing.T) {
	if n := memInfo([]byte("MemTotal:       16314772 kB\nMemFree: 1 kB\n")); n != 16314772*1024 {
		t.Errorf("memInfo = %d", n)
	}
}

// Detect never fails: whatever it finds, it has the cores.
func TestDetect(t *testing.T) {
	hw := Detect(context.Background())
	if hw == nil || hw.Cores < 1 {
		t.Fatalf("Detect = %+v", hw)
	}
}
