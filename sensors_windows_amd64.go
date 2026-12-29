package main

import (
	"os"
	"path/filepath"
	"strings"
	"unsafe"
)

// startSensors launches an installed sensor program that is not running:
// LibreHardwareMonitor first, else HWiNFO64. Windows asks for elevation itself.
// Only Program Files is searched, which ordinary users cannot write to.
func startSensors() string {
	running := map[string]bool{}
	for _, p := range (&collector{}).processes() {
		running[strings.ToLower(p.name)] = true
	}
	dir := os.Getenv("ProgramFiles")
	for _, app := range []struct{ name, folder, exe, hint string }{
		{"LibreHardwareMonitor", "LibreHardwareMonitor", "LibreHardwareMonitor.exe", "If CPU power stays empty, run setup-lhm.cmd."},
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
	return "No sensor program found; run setup-lhm.cmd for CPU power."
}
