package main

import (
	"fmt"
	"math"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var kernel = syscall.NewLazyDLL("kernel32.dll")

func systemDLL(name string) *syscall.LazyDLL {
	return syscall.NewLazyDLL(filepath.Join(systemDir(), name))
}

func systemDir() string {
	var buf [1024]uint16
	n, _, _ := kernel.NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 || n >= uintptr(len(buf)) {
		panic("Windows system directory unavailable")
	}
	return syscall.UTF16ToString(buf[:n])
}

var (
	nt             = systemDLL("ntdll.dll")
	queryProcesses = nt.NewProc("NtQuerySystemInformation")
	systemTimes    = kernel.NewProc("GetSystemTimes")
	openMap        = kernel.NewProc("OpenFileMappingW")
	copyData       = nt.NewProc("RtlMoveMemory")
	pdh            = systemDLL("pdh.dll")
	openQuery      = pdh.NewProc("PdhOpenQueryW")
	addCounter     = pdh.NewProc("PdhAddEnglishCounterW")
	collectData    = pdh.NewProc("PdhCollectQueryData")
	counterArray   = pdh.NewProc("PdhGetFormattedCounterArrayW")
	closeQuery     = pdh.NewProc("PdhCloseQuery")
)

func wide(s string) *uint16 { p, _ := syscall.UTF16PtrFromString(s); return p }
func launch(url string) error {
	r, _, e := systemDLL("shell32.dll").NewProc("ShellExecuteW").Call(0, uintptr(unsafe.Pointer(wide("open"))), uintptr(unsafe.Pointer(wide(url))), 0, 0, 1)
	if r <= 32 {
		return fmt.Errorf("browser: %v", e)
	}
	return nil
}

// Interpret only strings within the original OS result buffer.
func fromBuffer(b []byte, ptr uint64, size int) string {
	start := uint64(uintptr(unsafe.Pointer(&b[0])))
	if ptr < start || ptr-start >= uint64(len(b)) {
		return ""
	}
	b = b[ptr-start:]
	u := make([]uint16, 0, 64)
	for len(b) >= 2 && size >= 2 {
		v := le.Uint16(b)
		if v == 0 {
			break
		}
		u = append(u, v)
		b = b[2:]
		size -= 2
	}
	return string(utf16.Decode(u))
}

type collector struct {
	buf                    []byte
	query, counter, device uintptr
	gpuName                string
	nvPower, shutdown      *syscall.LazyProc
	lastPoll               uint64
	changed                time.Time
	retry                  time.Time
	targets                []string
	scanned                time.Time
	lhm                    *lhmClient
}

func (c *collector) processes() map[uint32]process {
	if len(c.buf) == 0 {
		c.buf = make([]byte, 2<<20)
	}
	var n uint32
	for {
		status, _, _ := queryProcesses.Call(5, uintptr(unsafe.Pointer(&c.buf[0])), uintptr(len(c.buf)), uintptr(unsafe.Pointer(&n)))
		if uint32(status) == 0xc0000004 && n < 64<<20 && int(n) >= len(c.buf) {
			c.buf = make([]byte, int(n)+256*1024)
			continue
		}
		if status != 0 || int(n) > len(c.buf) {
			return nil
		}
		break
	}
	out := map[uint32]process{}
	// SYSTEM_PROCESS_INFORMATION x64, before the thread array.
	b := c.buf[:n]
	for entry := b; len(entry) >= 96; {
		id := le.Uint32(entry[80:])
		if id != 0 {
			name := fromBuffer(b, le.Uint64(entry[64:]), int(le.Uint16(entry[56:])))
			if name == "" {
				name = fmt.Sprintf("PID %d", id)
			}
			out[id] = process{name, le.Uint64(entry[32:]), le.Uint64(entry[40:]) + le.Uint64(entry[48:]), le.Uint64(entry[24:])}
		}
		next := le.Uint32(entry)
		if next == 0 {
			break
		}
		if next < 96 || int(next) > len(entry) {
			return nil
		}
		entry = entry[next:]
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
func (c *collector) startCounters() {
	if c.query != 0 || time.Now().Before(c.retry) {
		return
	}
	c.retry = time.Now().Add(10 * time.Second)
	status, _, _ := openQuery.Call(0, 0, uintptr(unsafe.Pointer(&c.query)))
	if status != 0 {
		c.query = 0
		return
	}
	status, _, _ = addCounter.Call(c.query, uintptr(unsafe.Pointer(wide(`\GPU Engine(*)\Utilization Percentage`))), 0, uintptr(unsafe.Pointer(&c.counter)))
	if status != 0 {
		c.endCounters()
	}
}
func (c *collector) endCounters() {
	if c.query != 0 {
		closeQuery.Call(c.query)
		c.query = 0
		c.counter = 0
	}
}
func (c *collector) engines(s *sample) {
	c.startCounters()
	if c.query == 0 {
		return
	}
	if status, _, _ := collectData.Call(c.query); status != 0 {
		c.endCounters()
		return
	}
	var size, n uint32
	const double = 0x200
	status, _, _ := counterArray.Call(c.counter, double, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&n)), 0)
	if uint32(status) != 0x800007d2 || size < 24 || size > 32<<20 {
		return
	}
	b := make([]byte, int(size)+4096)
	size = uint32(len(b))
	status, _, _ = counterArray.Call(c.counter, double, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&b[0])))
	if status != 0 || int(n) > len(b)/24 {
		return
	}
	rows := make([]engineRate, 0, n)
	for i := 0; i < int(n); i++ {
		// PDH_FMT_COUNTERVALUE_ITEM_W (x64): name pointer, status, padding, double.
		v := b[i*24:]
		id, luid, ok := engineID(fromBuffer(b, le.Uint64(v), 1024))
		if ok {
			rows = append(rows, engineRate{id, luid, math.Float64frombits(le.Uint64(v[16:])), le.Uint32(v[8:]) <= 1})
		}
	}
	util, matched, mixed := gpuUsage(rows, c.targets)
	// A driver restart changes the LUID, so look the adapter up again.
	if len(c.targets) > 0 && !matched && len(rows) > 0 && time.Since(c.scanned) > 10*time.Second {
		c.scanAdapters()
		util, matched, mixed = gpuUsage(rows, c.targets)
	}
	if mixed {
		s.note = "GPU가 여러 개이고 측정 대상을 특정할 수 없어 GPU별 배분을 보류했습니다."
		return
	}
	// With a known target, no rows for it means no process is using it.
	if len(util) > 0 || (len(c.targets) > 0 && len(rows) > 0) {
		s.gpu = util
		s.gpuValid = true
	}
}
func (c *collector) initGPU() {
	lib := systemDLL("nvml.dll")
	init := lib.NewProc("nvmlInit_v2")
	stop := lib.NewProc("nvmlShutdown")
	get := lib.NewProc("nvmlDeviceGetHandleByIndex_v2")
	count := lib.NewProc("nvmlDeviceGetCount_v2")
	power := lib.NewProc("nvmlDeviceGetPowerUsage")
	name := lib.NewProc("nvmlDeviceGetName")
	for _, p := range []*syscall.LazyProc{init, stop, get, count, power, name} {
		if p.Find() != nil {
			return
		}
	}
	if r, _, _ := init.Call(); r != 0 {
		return
	}
	c.shutdown = stop
	var n uint32
	if r, _, _ := count.Call(uintptr(unsafe.Pointer(&n))); r != 0 || n != 1 {
		return
	}
	if r, _, _ := get.Call(0, uintptr(unsafe.Pointer(&c.device))); r != 0 {
		return
	}
	c.nvPower = power
	var gpu [128]byte
	if r, _, _ := name.Call(c.device, uintptr(unsafe.Pointer(&gpu[0])), uintptr(len(gpu))); r == 0 {
		c.gpuName = cstring(gpu[:])
	}
}
func mappedCopy(h syscall.Handle, n int) []byte {
	ptr, err := syscall.MapViewOfFile(h, 4, 0, 0, uintptr(n))
	if err != nil {
		return nil
	}
	defer syscall.UnmapViewOfFile(ptr)
	data := make([]byte, n)
	copyData.Call(uintptr(unsafe.Pointer(&data[0])), ptr, uintptr(n))
	return data
}
func (c *collector) hwinfo() (*float64, *float64) {
	h, _, _ := openMap.Call(4, 0, uintptr(unsafe.Pointer(wide(`Global\HWiNFO_SENS_SM2`))))
	if h == 0 {
		return nil, nil
	}
	handle := syscall.Handle(h)
	defer syscall.CloseHandle(handle)
	header := mappedCopy(handle, 44)
	n := sectionSize(header)
	if n == 0 {
		return nil, nil
	}
	data := mappedCopy(handle, n)
	if len(data) < 44 || le.Uint64(data[12:]) != le.Uint64(header[12:]) {
		return nil, nil
	}
	poll := le.Uint64(data[12:])
	if poll != c.lastPoll {
		c.lastPoll = poll
		c.changed = time.Now()
	}
	if time.Since(c.changed) > 15*time.Second {
		return nil, nil
	}
	return powers(data)
}
func (c *collector) read() sample {
	s := sample{t: time.Now(), gpuName: c.gpuName}
	var k, u uint64
	if r, _, _ := systemTimes.Call(uintptr(unsafe.Pointer(&s.idle)), uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&u))); r != 0 {
		s.total = k + u
		s.proc = c.processes()
	}
	if s.proc == nil {
		s.note = "Windows CPU 통계 읽기 실패"
	}
	c.engines(&s)
	s.cpuPower, s.gpuPower = c.hwinfo()
	if s.gpuPower != nil {
		s.gpuSource = "HWiNFO"
	}
	if s.cpuPower != nil {
		s.cpuSource = "HWiNFO"
	}
	// LibreHardwareMonitor has no sharing time limit, so it takes precedence.
	if w := c.lhm.cpuPower(); w != nil {
		s.cpuPower, s.cpuSource = w, "LibreHardwareMonitor"
	}
	if c.nvPower != nil {
		var mw uint32
		if r, _, _ := c.nvPower.Call(c.device, uintptr(unsafe.Pointer(&mw))); r == 0 && mw > 0 && mw <= 2500000 {
			s.gpuSource = "NVML"
			s.gpuPower = number(float64(mw) / 1000)
		}
	}
	if runtime.NumCPU() > 64 {
		s.note = "논리 프로세서가 64개를 넘는 시스템은 CPU 통계가 부정확할 수 있습니다."
	}
	return s
}
func newCollector() *collector {
	c := &collector{lhm: newLHM(lhmURL)}
	c.initGPU()
	c.scanAdapters()
	fmt.Printf("GPU adapters: %+v\nGPU targets: %q (NVML %t)\n", adapters(), c.targets, c.nvPower != nil)
	return c
}
func (c *collector) scanAdapters() {
	c.scanned = time.Now()
	c.targets = targetAdapters(adapters(), c.nvPower != nil)
}
func (c *collector) close() {
	c.endCounters()
	if c.shutdown != nil {
		c.shutdown.Call()
	}
}
