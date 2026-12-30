package main

import (
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	versionDLL     = systemDLL("version.dll")
	versionSize    = versionDLL.NewProc("GetFileVersionInfoSizeW")
	versionInfo    = versionDLL.NewProc("GetFileVersionInfoW")
	versionValue   = versionDLL.NewProc("VerQueryValueW")
	logicalDrives  = kernel.NewProc("GetLogicalDrives")
	queryDosDevice = kernel.NewProc("QueryDosDeviceW")
	advapi         = systemDLL("advapi32.dll")
	openSCManager  = advapi.NewProc("OpenSCManagerW")
	enumServices   = advapi.NewProc("EnumServicesStatusExW")
	closeSCHandle  = advapi.NewProc("CloseServiceHandle")
)

// File reads allowed per sample, so that the first list of a few hundred
// processes does not stall the sampler.
const readsPerSample = 30

// describer reads file descriptions of running programs. It needs no handle to
// the process and no elevation.
type describer struct {
	buf    []uint16
	drives map[string]string // device name to drive letter
	cache  map[string]string // description by file path
	reads  int               // left in this sample
	mapped bool              // drives were read in this sample
}

func newDescriber() *describer {
	return &describer{buf: make([]uint16, 32767), cache: map[string]string{}, drives: driveLetters()}
}

// next starts a new sample.
func (d *describer) next() { d.reads, d.mapped = readsPerSample, false }

func (d *describer) describe(pid uint32) (string, bool) {
	native := d.imagePath(pid)
	if native == "" {
		return "", true
	}
	path := dosPath(native, d.drives)
	if path == "" && !d.mapped { // a drive may have appeared
		d.drives, d.mapped = driveLetters(), true
		path = dosPath(native, d.drives)
	}
	if path == "" {
		return "", true
	}
	key := strings.ToLower(path)
	if s, ok := d.cache[key]; ok {
		return s, true
	}
	if d.reads <= 0 {
		return "", false
	}
	d.reads--
	s := fileDescription(path)
	d.cache[key] = s
	return s, true
}

// imagePath asks for the native path of a process by ID
// (SystemProcessIdInformation).
func (d *describer) imagePath(pid uint32) string {
	info := struct {
		pid         uintptr
		length, max uint16
		buffer      *uint16
	}{pid: uintptr(pid), max: uint16(len(d.buf) * 2), buffer: &d.buf[0]}
	status, _, _ := queryProcesses.Call(0x58, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info), 0)
	runtime.KeepAlive(d.buf)
	if uint32(status) != 0 || int(info.length) > len(d.buf)*2 {
		return ""
	}
	return string(utf16.Decode(d.buf[:info.length/2]))
}

func driveLetters() map[string]string {
	out := map[string]string{}
	mask, _, _ := logicalDrives.Call()
	for i := range 26 {
		if mask&(1<<i) == 0 {
			continue
		}
		drive := string(rune('A'+i)) + ":"
		var buf [1024]uint16
		if n, _, _ := queryDosDevice.Call(uintptr(unsafe.Pointer(wide(drive))), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); n == 0 {
			continue
		}
		if device := syscall.UTF16ToString(buf[:]); strings.HasPrefix(device, `\Device\`) {
			out[device] = drive
		}
	}
	return out
}

// fileDescription returns the FileDescription of an executable in the user's
// language where the file carries it, or "".
func fileDescription(path string) string {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return ""
	}
	var handle uint32
	size, _, _ := versionSize.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&handle)))
	if size == 0 || size > 1<<20 {
		return ""
	}
	b := make([]byte, size)
	if r, _, _ := versionInfo.Call(uintptr(unsafe.Pointer(p)), 0, size, uintptr(unsafe.Pointer(&b[0]))); r == 0 {
		return ""
	}
	// query returns the address and length of one value inside b.
	query := func(sub string) (uint64, int) {
		var ptr uintptr
		var n uint32
		r, _, _ := versionValue.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(wide(sub))), uintptr(unsafe.Pointer(&ptr)), uintptr(unsafe.Pointer(&n)))
		if r == 0 {
			return 0, 0
		}
		return uint64(ptr), int(n)
	}
	var languages []string
	if ptr, n := query(`\VarFileInfo\Translation`); n >= 4 {
		start := uint64(uintptr(unsafe.Pointer(&b[0])))
		if ptr >= start && ptr-start+uint64(n) <= uint64(len(b)) {
			for t := b[ptr-start:][:n]; len(t) >= 4; t = t[4:] {
				languages = append(languages, fmt.Sprintf("%04x%04x", le.Uint16(t), le.Uint16(t[2:])))
			}
		}
	}
	for _, language := range append(languages, "040904b0", "040904e4", "000004b0") {
		if ptr, n := query(`\StringFileInfo\` + language + `\FileDescription`); n > 0 {
			if s := strings.TrimSpace(fromBuffer(b, ptr, n*2)); s != "" {
				return s
			}
		}
	}
	return ""
}

// runningServices lists the services of each process that hosts any.
func runningServices() map[uint32][]service {
	manager, _, _ := openSCManager.Call(0, 0, 0x0001|0x0004) // connect, enumerate
	if manager == 0 {
		return nil
	}
	defer closeSCHandle.Call(manager)
	b := make([]byte, 256<<10) // the documented maximum
	out := map[uint32][]service{}
	var needed, count, resume uint32
	for {
		// SC_ENUM_PROCESS_INFO, SERVICE_WIN32, SERVICE_ACTIVE
		r, _, err := enumServices.Call(manager, 0, 0x30, 1, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), uintptr(unsafe.Pointer(&needed)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&resume)), 0)
		if r == 0 && err != syscall.ERROR_MORE_DATA {
			return nil
		}
		// ENUM_SERVICE_STATUS_PROCESSW (x64): name, display name, then nine
		// DWORDs of which the eighth is the process ID.
		for i := 0; i < int(count) && (i+1)*56 <= len(b); i++ {
			e := b[i*56:]
			if pid := le.Uint32(e[44:]); pid != 0 {
				out[pid] = append(out[pid], service{fromBuffer(b, le.Uint64(e), 512), fromBuffer(b, le.Uint64(e[8:]), 512)})
			}
		}
		if r != 0 || count == 0 {
			return out
		}
	}
}
