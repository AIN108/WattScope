package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

// offerSetup asks before installing anything.
func offerSetup() bool {
	config := filepath.Join(os.Getenv("ProgramFiles"), "LibreHardwareMonitor", "LibreHardwareMonitor.config")
	if b, err := os.ReadFile(config); err == nil && webServerEnabled(b) {
		return false
	}
	for _, p := range (&collector{}).processes() {
		if strings.EqualFold(p.name, "LibreHardwareMonitor.exe") {
			return false
		}
	}
	fmt.Println("CPU 전력을 읽으려면 LibreHardwareMonitor 설정이 필요합니다.")
	fmt.Println("winget으로 PawnIO 드라이버와 LibreHardwareMonitor를 설치하고(각 설치 약관에 동의),")
	fmt.Println("웹 서버를 켜고, 외부에서 오는 8085 접속을 방화벽에서 차단합니다.")
	fmt.Print("진행할까요? [y/N] ")
	answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	return yes(answer)
}

// startSensors launches an installed sensor program that is not running:
// LibreHardwareMonitor first, else HWiNFO64. Windows asks for elevation itself.
// Only Program Files is searched, which ordinary users cannot write to.
func startSensors() string {
	if offerSetup() {
		return installLHM()
	}
	running := map[string]bool{}
	for _, p := range (&collector{}).processes() {
		running[strings.ToLower(p.name)] = true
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
