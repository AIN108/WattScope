package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// installLHM runs the embedded setup script elevated. The script also starts LHM.
func installLHM() string {
	shell := filepath.Join(systemDir(), "WindowsPowerShell", "v1.0", "powershell.exe")
	args := "-NoProfile -EncodedCommand " + encodedSetup()
	r, _, _ := systemDLL("shell32.dll").NewProc("ShellExecuteW").Call(0, uintptr(unsafe.Pointer(wide("runas"))), uintptr(unsafe.Pointer(wide(shell))), uintptr(unsafe.Pointer(wide(args))), 0, 1)
	if r <= 32 {
		return "설치를 시작하지 못했습니다(취소 또는 차단)."
	}
	return "설치 창에서 진행 중입니다. 끝나면 CPU 전력이 자동으로 표시됩니다."
}

const taskName = "WattScope-LHM"

func schtasks(args ...string) error {
	c := exec.Command(filepath.Join(systemDir(), "schtasks.exe"), args...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return c.Run()
}

// needsSensorProgram reports whether Windows and the graphics drivers leave
// something unread: the processor package (no built-in energy meter), or an Intel
// graphics card, which only LibreHardwareMonitor reads.
func needsSensorProgram() bool {
	var meter energyMeter
	defer meter.close()
	for try := 0; ; try++ {
		if pkg, _ := meter.powers(); pkg != nil {
			break
		}
		if try == 3 || meter.query == 0 { // query is 0 when there is no such counter
			return true
		}
		time.Sleep(time.Second)
	}
	return slices.ContainsFunc(groupGPUs(adapters()), func(d gpuDevice) bool {
		return d.vendor == vendorIntel && !d.integrated
	})
}

// needsSetup reports whether LibreHardwareMonitor still has to be installed or
// configured by the setup script.
func needsSetup() bool {
	for _, p := range (&collector{}).processes() {
		if strings.EqualFold(p.name, "LibreHardwareMonitor.exe") {
			return false
		}
	}
	config := filepath.Join(os.Getenv("ProgramFiles"), "LibreHardwareMonitor", "LibreHardwareMonitor.config")
	b, err := os.ReadFile(config)
	return err != nil || !webServerEnabled(b) || schtasks("/query", "/tn", taskName) != nil
}

// startSensors launches an installed sensor program that is not running:
// LibreHardwareMonitor first, else HWiNFO64. Windows asks for elevation itself.
// Only Program Files is searched, which ordinary users cannot write to.
func startSensors() string {
	// Windows shows one elevation prompt; cancelling it skips the installation.
	if needsSetup() {
		fmt.Println("CPU 전력 측정 준비: PawnIO 드라이버와 LibreHardwareMonitor를 설치합니다.")
		fmt.Println("웹 서버(8085)를 켜고 외부 접속은 차단하며, 이후 확인 창 없이 실행하도록 예약 작업을 등록합니다.")
		return installLHM()
	}
	running := map[string]bool{}
	for _, p := range (&collector{}).processes() {
		running[strings.ToLower(p.name)] = true
	}
	// The task registered by setup starts it elevated without another prompt.
	if !running["librehardwaremonitor.exe"] && schtasks("/run", "/tn", taskName) == nil {
		return "LibreHardwareMonitor started."
	}
	dir := os.Getenv("ProgramFiles")
	for _, app := range []struct{ name, folder, exe, hint string }{
		{"LibreHardwareMonitor", "LibreHardwareMonitor", "LibreHardwareMonitor.exe", "If CPU power stays empty, turn on its Remote Web Server."},
		{"HWiNFO64", "HWiNFO64", "HWiNFO64.EXE", "Open its sensors and enable Shared Memory Support."},
	} {
		if running[strings.ToLower(app.exe)] {
			return app.name + " is already running. " + app.hint
		}
		path := filepath.Join(dir, app.folder, app.exe)
		if info, err := os.Stat(path); dir == "" || err != nil || info.IsDir() {
			continue
		}
		r, _, _ := systemDLL("shell32.dll").NewProc("ShellExecuteW").Call(0, uintptr(unsafe.Pointer(wide("open"))), uintptr(unsafe.Pointer(wide(path))), 0, uintptr(unsafe.Pointer(wide(filepath.Dir(path)))), 7)
		if r <= 32 {
			return app.name + " did not start (cancelled or blocked)."
		}
		return app.name + " started. " + app.hint
	}
	return "No sensor program found; CPU power needs one or a manual model."
}
