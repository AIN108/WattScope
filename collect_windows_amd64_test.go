package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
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
	t.Logf("adapters %+v, GPUs %+v", all, groupGPUs(all))
}

// Machines without the meter, an AMD driver or a sensor program (such as CI
// runners) must be handled quietly.
func TestOptionalSources(t *testing.T) {
	var meter energyMeter
	defer meter.close()
	meter.read()
	time.Sleep(time.Second)
	pkg, igpu := meter.powers()
	time.Sleep(time.Second)
	amd := newAMDDriver()
	if amd != nil {
		defer amd.close()
		for _, g := range amd.gpus {
			amd.power(g)
		}
	}
	t.Logf("energy meter %v (package %v, graphics %v); AMD driver %t; battery %t",
		meter.read(), pkg != nil, igpu != nil, amd != nil, onBattery())
}

// The cycle count read from the process list must be the one Windows reports
// for the same process; a wrong offset would be off by orders of magnitude.
func TestProcessCycles(t *testing.T) {
	get := kernel.NewProc("QueryProcessCycleTime")
	self, err := syscall.GetCurrentProcess()
	if err != nil {
		t.Fatal(err)
	}
	for stop := time.Now().Add(200 * time.Millisecond); time.Now().Before(stop); {
	}
	var before, after uint64
	get.Call(uintptr(self), uintptr(unsafe.Pointer(&before)))
	got := (&collector{}).processes()[uint32(os.Getpid())].cycles
	get.Call(uintptr(self), uintptr(unsafe.Pointer(&after)))
	if before == 0 || got < before/2 || got > after*2 {
		t.Fatalf("cycles %d, Windows reports %d..%d", got, before, after)
	}
}

// Threads that have exited must stay in the count, or a process that replaces
// its worker threads would lose their share of the split.
func TestExitedThreadCycles(t *testing.T) {
	query := kernel.NewProc("QueryThreadCycleTime")
	current := kernel.NewProc("GetCurrentThread")
	read := func() uint64 { return (&collector{}).processes()[uint32(os.Getpid())].cycles }
	before := read()
	done := make(chan [2]uint64)
	go func() {
		runtime.LockOSThread() // the thread ends with this goroutine
		thread, _, _ := current.Call()
		var start, end uint64
		query.Call(thread, uintptr(unsafe.Pointer(&start)))
		for stop := time.Now().Add(300 * time.Millisecond); time.Now().Before(stop); {
		}
		query.Call(thread, uintptr(unsafe.Pointer(&end)))
		done <- [2]uint64{start, end}
	}()
	thread := <-done
	time.Sleep(500 * time.Millisecond)
	// The runtime may hand the goroutine a thread that has already run, so only
	// what it used here counts.
	after, spent := read(), thread[1]-thread[0]
	t.Logf("thread had used %d cycles, then %d; process grew by %d", thread[0], spent, int64(after-before))
	if spent == 0 || after < before || after-before < spent*9/10 {
		t.Fatalf("process grew by %d cycles, exited thread used %d", int64(after-before), spent)
	}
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

// The process path by ID, the version resource, the service list and the parent
// offset can only be checked on Windows.
func TestWindowsNames(t *testing.T) {
	d := newDescriber()
	d.next()
	path := dosPath(d.imagePath(uint32(os.Getpid())), d.drives)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(filepath.Base(path), filepath.Base(self)) {
		t.Fatalf("own path %q, want %q", path, self)
	}
	host := fileDescription(filepath.Join(systemDir(), "svchost.exe"))
	if host == "" {
		t.Fatal("no description for svchost.exe")
	}
	c := newCollector()
	defer c.close()
	s := c.read()
	named, hosts := 0, 0
	for id, l := range s.labels {
		if l.title != "" {
			named++
		}
		if strings.EqualFold(s.proc[id].name, serviceHost) && l.group != "" {
			hosts++
		}
	}
	if named == 0 || hosts == 0 {
		t.Fatalf("labels: %d named, %d service hosts", named, hosts)
	}
	if parent := c.parents[uint32(os.Getpid())]; int(parent) != os.Getppid() {
		t.Fatalf("parent %d, want %d", parent, os.Getppid())
	}
	t.Logf("%s | %s | %d processes, %d named, %d service hosts", path, host, len(s.proc), named, hosts)
}

func TestWindowsBattery(t *testing.T) {
	var state [32]byte
	if status, _, _ := powerInfo.Call(5, 0, 0, uintptr(unsafe.Pointer(&state[0])), uintptr(len(state))); uint32(status) != 0 {
		t.Fatalf("CallNtPowerInformation: %#x", uint32(status))
	}
	t.Logf("state % x, battery %+v", state, readBattery())
}
