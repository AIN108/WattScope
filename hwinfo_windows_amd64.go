package main

import (
	"os"
	"path/filepath"
	"strings"
	"unsafe"
)

// startHWiNFO launches an installed HWiNFO64 when it is not running. Windows
// asks for elevation itself. Its settings are left untouched.
func startHWiNFO() string {
	for _, p := range (&collector{}).processes() {
		if strings.EqualFold(p.name, "HWiNFO64.exe") {
			return "HWiNFO64 is already running."
		}
	}
	dir := os.Getenv("ProgramFiles")
	path := filepath.Join(dir, "HWiNFO64", "HWiNFO64.EXE")
	if info, err := os.Stat(path); dir == "" || err != nil || info.IsDir() {
		return "HWiNFO64 not found; CPU power needs HWiNFO64 or a manual model."
	}
	r, _, _ := systemDLL("shell32.dll").NewProc("ShellExecuteW").Call(0, uintptr(unsafe.Pointer(wide("open"))), uintptr(unsafe.Pointer(wide(path))), 0, uintptr(unsafe.Pointer(wide(filepath.Dir(path)))), 7)
	if r <= 32 {
		return "HWiNFO64 did not start (cancelled or blocked)."
	}
	return "HWiNFO64 started. Open its sensors and enable Shared Memory Support."
}
