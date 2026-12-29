package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func TestWindowsSampler(t *testing.T) {
	c := newCollector()
	defer c.close()
	m := meter{cfg: Config{CPUModel: 65}}
	m.update(c.read())
	time.Sleep(time.Second)
	s := m.update(c.read())
	if !s.Ready || s.CPU == nil || len(s.Rows) < 1 || s.W == nil {
		t.Fatalf("sampler unavailable: %s", s.Note)
	}
	t.Logf("CPU snapshot OK; GPU counters %t; CPU power %t; GPU power %t", s.Engines, s.CPUW != nil, s.GPUW != nil)
}

func TestAdapters(t *testing.T) {
	if n := unsafe.Sizeof(adapterDesc{}); n != 312 {
		t.Fatal("DXGI_ADAPTER_DESC1 size", n)
	}
	all := adapters()
	if len(all) == 0 {
		t.Fatal("DXGI enumeration failed")
	}
	t.Logf("adapters %+v, targets %q", all, targetAdapters(all, false))
}

// The setup script must parse and write settings on Windows PowerShell 5.1.
func TestSetupScript(t *testing.T) {
	config := filepath.Join(t.TempDir(), "LibreHardwareMonitor.config")
	for i := 0; i < 2; i++ { // create, then update
		out, err := exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", `scripts\setup-lhm.ps1`, "-ConfigPath", config).CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
	}
	b, err := os.ReadFile(config)
	if err != nil || strings.Count(string(b), `key="runWebServerMenuItem" value="true"`) != 1 {
		t.Fatal(err, string(b))
	}
}
