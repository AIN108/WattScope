package main

import (
	"fmt"
	"math"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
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
	powerStatus    = kernel.NewProc("GetSystemPowerStatus")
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
	buf               []byte
	query, counter    uintptr // GPU engine counters
	meter             energyMeter
	devices           []uintptr // NVML handles
	nvPower, shutdown *syscall.LazyProc
	amd               *amdDriver
	lastPoll          uint64
	changed           time.Time
	retry             time.Time
	gpus              []gpuDevice
	scanned           time.Time
	lhm               *lhmClient
	parents           map[uint32]uint32
	names             namer
	describer         *describer
}

const (
	formatDouble = 0x200
	formatNoCap  = 0x8000 // do not limit values to 100
)

// counterItems reads every instance of a wildcard counter.
func counterItems(counter uintptr, format uintptr, use func(name string, v float64, valid bool)) bool {
	var size, n uint32
	status, _, _ := counterArray.Call(counter, format, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&n)), 0)
	if uint32(status) != 0x800007d2 || size < 24 || size > 32<<20 {
		return false
	}
	b := make([]byte, int(size)+4096)
	size = uint32(len(b))
	status, _, _ = counterArray.Call(counter, format, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&b[0])))
	if status != 0 || int(n) > len(b)/24 {
		return false
	}
	for i := 0; i < int(n); i++ {
		// PDH_FMT_COUNTERVALUE_ITEM_W (x64): name pointer, status, padding, double.
		v := b[i*24:]
		use(fromBuffer(b, le.Uint64(v), 1024), math.Float64frombits(le.Uint64(v[16:])), le.Uint32(v[8:]) <= 1)
	}
	return true
}

// energyMeter reads the processor's energy counters that Windows itself
// publishes (Energy Metering Interface). No driver or elevation is needed. The
// counters exist on most Windows 11 PCs, not in virtual machines.
type energyMeter struct {
	query, counter uintptr
	retry          time.Time
	graphics       bool // the integrated GPU channel has reported power
}

// read returns power in milliwatts by instance name, nil when there is none.
func (m *energyMeter) read() map[string]float64 {
	if m.query == 0 {
		if time.Now().Before(m.retry) {
			return nil
		}
		m.retry = time.Now().Add(time.Minute)
		if status, _, _ := openQuery.Call(0, 0, uintptr(unsafe.Pointer(&m.query))); status != 0 {
			m.query = 0
			return nil
		}
		if status, _, _ := addCounter.Call(m.query, uintptr(unsafe.Pointer(wide(`\Energy Meter(*)\Power`))), 0, uintptr(unsafe.Pointer(&m.counter))); status != 0 {
			m.close()
			return nil
		}
		collectData.Call(m.query)
		return nil // power needs two collections some time apart
	}
	if status, _, _ := collectData.Call(m.query); status != 0 {
		return nil
	}
	out := map[string]float64{}
	counterItems(m.counter, formatDouble|formatNoCap, func(name string, v float64, valid bool) {
		if valid && name != "_Total" {
			out[name] = v
		}
	})
	if len(out) == 0 {
		return nil
	}
	return out
}

// powers returns package and integrated GPU power in watts. A graphics channel
// that has only ever read zero is treated as absent.
func (m *energyMeter) powers() (pkg, igpu *float64) {
	pkg, igpu = meterPowers(m.read())
	if igpu != nil && *igpu > 0 {
		m.graphics = true
	}
	if !m.graphics {
		igpu = nil
	}
	return
}

func (m *energyMeter) close() {
	if m.query != 0 {
		closeQuery.Call(m.query)
		m.query, m.counter = 0, 0
	}
}

// processes also records each process's parent in c.parents.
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
	c.parents = map[uint32]uint32{}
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
			c.parents[id] = le.Uint32(entry[88:])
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

// engines returns the GPUs with their activity per process; a nil map means the
// counters show nothing for that GPU.
func (c *collector) engines() ([]gpuDevice, []map[uint32]float64) {
	none := func() ([]gpuDevice, []map[uint32]float64) {
		return c.gpus, make([]map[uint32]float64, len(c.gpus))
	}
	c.startCounters()
	if c.query == 0 {
		return none()
	}
	if status, _, _ := collectData.Call(c.query); status != 0 {
		c.endCounters()
		return none()
	}
	var rows []engineRate
	ok := counterItems(c.counter, formatDouble, func(name string, v float64, valid bool) {
		if id, luid, ok := engineID(name); ok {
			rows = append(rows, engineRate{id, luid, v, valid})
		}
	})
	if !ok || len(rows) == 0 {
		return none()
	}
	gpus, util := gpuUsage(rows, c.gpus)
	// A driver restart changes the LUID, so look the adapters up again.
	if !slices.ContainsFunc(util, func(u map[uint32]float64) bool { return u != nil }) && time.Since(c.scanned) > 10*time.Second {
		c.scanAdapters()
		gpus, util = gpuUsage(rows, c.gpus)
	}
	return gpus, util
}
func (c *collector) initGPU() {
	lib := systemDLL("nvml.dll")
	init := lib.NewProc("nvmlInit_v2")
	stop := lib.NewProc("nvmlShutdown")
	get := lib.NewProc("nvmlDeviceGetHandleByIndex_v2")
	count := lib.NewProc("nvmlDeviceGetCount_v2")
	power := lib.NewProc("nvmlDeviceGetPowerUsage")
	for _, p := range []*syscall.LazyProc{init, stop, get, count, power} {
		if p.Find() != nil {
			return
		}
	}
	if r, _, _ := init.Call(); r != 0 {
		return
	}
	c.shutdown = stop
	var n uint32
	if r, _, _ := count.Call(uintptr(unsafe.Pointer(&n))); r != 0 || n == 0 || n > 64 {
		return
	}
	for i := 0; i < int(n); i++ {
		var device uintptr
		if r, _, _ := get.Call(uintptr(i), uintptr(unsafe.Pointer(&device))); r != 0 {
			c.devices = nil
			return
		}
		c.devices = append(c.devices, device)
	}
	c.nvPower = power
}

// nvml returns the power of all NVIDIA GPUs together, nil if any is unreadable.
func (c *collector) nvml() *float64 {
	if c.nvPower == nil {
		return nil
	}
	total := 0.
	for _, device := range c.devices {
		var mw uint32
		if r, _, _ := c.nvPower.Call(device, uintptr(unsafe.Pointer(&mw))); r != 0 || mw == 0 || mw > 2500000 {
			return nil
		}
		total += float64(mw) / 1000
	}
	return number(total)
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

// onBattery reports whether the PC runs on battery power.
func onBattery() bool {
	var status [12]byte // SYSTEM_POWER_STATUS; the first byte is ACLineStatus
	r, _, _ := powerStatus.Call(uintptr(unsafe.Pointer(&status[0])))
	return r != 0 && status[0] == 0
}

func (c *collector) read() sample {
	s := sample{t: time.Now(), battery: onBattery()}
	var k, u uint64
	if r, _, _ := systemTimes.Call(uintptr(unsafe.Pointer(&s.idle)), uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&u))); r != 0 {
		s.total = k + u
		s.proc = c.processes()
	}
	if s.proc == nil {
		s.note = "Windows CPU 통계 읽기 실패"
	} else {
		c.describer.next()
		s.labels = c.names.labels(s.proc, c.parents)
	}
	s.pack = readBattery()
	pkg, igpu := c.meter.powers()
	lhm := c.lhm.read()
	hwCPU, hwGPU := c.hwinfo()
	switch {
	case pkg != nil:
		s.cpuPower, s.cpuSource = pkg, sourceWindows
	case lhm.cpu != nil: // no sharing time limit, unlike HWiNFO
		s.cpuPower, s.cpuSource = lhm.cpu, "LibreHardwareMonitor"
	case hwCPU != nil:
		s.cpuPower, s.cpuSource = hwCPU, "HWiNFO"
	}
	gpus, util := c.engines()
	for i, d := range gpus {
		// A GPU without counters or a meter is a virtual or sleeping adapter.
		g := gpuReading{key: d.key, name: d.name, util: util[i], integrated: d.integrated, inseparable: d.integrated && d.vendor == vendorAMD}
		switch {
		case d.vendor == vendorNVIDIA:
			g.power, g.source = c.nvml(), "NVML"
		case d.vendor == vendorIntel && d.integrated && igpu != nil:
			g.power, g.source = igpu, sourceWindows
		case d.vendor == vendorAMD && !d.integrated && c.amd != nil:
			// An integrated AMD GPU stays inside the package reading.
			g.power, g.source = c.amd.total(matchAMD(c.amd.gpus, d.device, amdDiscrete(gpus) == 1)), "AMD 드라이버"
		}
		if g.power == nil {
			if kind := lhmKind(d); kind != "" {
				g.power, g.source = lhm.gpu(kind, d.name), "LibreHardwareMonitor"
			}
		}
		if g.power == nil {
			g.source = ""
		}
		if g.util != nil || g.power != nil {
			s.gpus = append(s.gpus, g)
		}
	}
	// HWiNFO reports one unnamed "GPU Power": use it for the only discrete GPU,
	// or the only GPU, when nothing else reads it.
	if hwGPU != nil && len(s.gpus) > 0 && s.gpus[0].power == nil && !s.gpus[0].inseparable && (len(s.gpus) == 1 || s.gpus[1].integrated && !s.gpus[0].integrated) {
		s.gpus[0].power, s.gpus[0].source = hwGPU, "HWiNFO"
	}
	if runtime.NumCPU() > 64 {
		s.note = "논리 프로세서가 64개를 넘는 시스템은 CPU 통계가 부정확할 수 있습니다."
	}
	return s
}

func amdDiscrete(gpus []gpuDevice) (n int) {
	for _, d := range gpus {
		if d.vendor == vendorAMD && !d.integrated {
			n++
		}
	}
	return
}

// lhmKind is the LibreHardwareMonitor category whose power belongs to a GPU. An
// AMD integrated GPU is left inside the package reading.
func lhmKind(d gpuDevice) string {
	switch {
	case d.vendor == vendorNVIDIA:
		return "nvidia"
	case d.vendor == vendorAMD && !d.integrated:
		return "amd"
	case d.vendor == vendorIntel && d.integrated:
		return "intel-integrated"
	case d.vendor == vendorIntel:
		return "intel"
	}
	return ""
}

const sourceWindows = "Windows 내장 계측"

func newCollector() *collector {
	c := &collector{lhm: newLHM(lhmURL), describer: newDescriber()}
	c.names = namer{describe: c.describer.describe, services: runningServices}
	c.initGPU()
	c.amd = newAMDDriver()
	c.scanAdapters()
	c.report()
	return c
}

// report prints what was found, to tell unsupported hardware apart.
func (c *collector) report() {
	for _, d := range c.gpus {
		kind := "discrete"
		if d.integrated {
			kind = "integrated"
		}
		fmt.Printf("GPU: %s (%s, %d adapter entries)\n", d.name, kind, len(d.luids))
	}
	c.meter.read()
	time.Sleep(time.Second)
	var names []string
	for name := range c.meter.read() {
		names = append(names, name)
	}
	sort.Strings(names)
	amd := 0
	if c.amd != nil {
		amd = len(c.amd.gpus)
	}
	fmt.Printf("Windows energy meter: %v | NVML GPUs: %d | AMD GPUs: %d\n", names, len(c.devices), amd)
}
func (c *collector) scanAdapters() {
	c.scanned = time.Now()
	c.gpus = groupGPUs(adapters())
}
func (c *collector) close() {
	c.endCounters()
	c.meter.close()
	if c.shutdown != nil {
		c.shutdown.Call()
	}
	if c.amd != nil {
		c.amd.close()
	}
}
