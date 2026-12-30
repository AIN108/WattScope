package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

var le = binary.LittleEndian

func cstring(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	return strings.TrimSpace(string(b))
}

// Public HWiNFO SM2 packed layout. Section strides depend on the provider version.
func sectionSize(b []byte) int {
	if len(b) < 44 || string(b[:4]) != "SiWH" && string(b[:4]) != "HWiS" {
		return 0
	}
	off, stride, n := le.Uint32(b[32:]), le.Uint32(b[36:]), le.Uint32(b[40:])
	if off < 44 || off > 16000000 || stride < 316 || stride > 4096 || n == 0 || n > 16000 {
		return 0
	}
	size := int(off) + int(stride)*int(n)
	if size > 16<<20 {
		return 0
	}
	return size
}
func powers(b []byte) (cpu, gpu *float64) {
	if size := sectionSize(b); size == 0 || size > len(b) {
		return nil, nil
	}
	off, stride, n := int(le.Uint32(b[32:])), int(le.Uint32(b[36:])), int(le.Uint32(b[40:]))
	var cpus, smus, gpus int
	var smu *float64
	for i := 0; i < n; i++ {
		e := b[off+i*stride : off+(i+1)*stride]
		if le.Uint32(e) != 5 || cstring(e[268:284]) != "W" {
			continue
		}
		w := math.Float64frombits(le.Uint64(e[284:]))
		if !(w > 0 && w <= 2500) {
			continue
		}
		switch cstring(e[12:140]) {
		case "CPU Package Power":
			cpu = number(w)
			cpus++
		case "CPU Package Power (SMU)":
			smu = number(w)
			smus++
		case "GPU Power":
			gpu = number(w)
			gpus++
		}
	}
	// Prefer the plain reading; SMU is the fallback. Duplicates of one label are ambiguous.
	if cpus == 0 && smus == 1 {
		cpu = smu
	} else if cpus != 1 {
		cpu = nil
	}
	if gpus != 1 {
		gpu = nil
	}
	return
}
func engineID(name string) (uint32, string, bool) {
	parts := strings.SplitN(strings.ToLower(name), "_", 8)
	if len(parts) < 8 || parts[0] != "pid" || parts[2] != "luid" || parts[5] != "phys" {
		return 0, "", false
	}
	pid, err := strconv.ParseUint(parts[1], 10, 32)
	return uint32(pid), parts[3] + "_" + parts[4] + "_" + parts[6], err == nil
}

type adapter struct {
	name                                string
	vendor, device, subsystem, revision uint32
	low                                 uint32
	high                                int32
	dedicated                           uint64 // bytes of the GPU's own memory
	software                            bool
}

const (
	vendorNVIDIA = 0x10de
	vendorAMD    = 0x1002
	vendorIntel  = 0x8086
)

// gpuDevice is one physical GPU with every adapter Windows lists for it.
type gpuDevice struct {
	key, name  string
	vendor     uint32
	device     uint32
	integrated bool     // shares the processor package
	luids      []string // engineID LUID prefixes
}

// groupGPUs merges adapter entries into physical GPUs. Windows can list one card
// more than once (virtual displays, remote desktop) with the same hardware ids.
// All NVIDIA entries form one group because NVML power is read for all of them.
// Adapters of other makers (virtual displays) are listed only when there is
// nothing else. Discrete GPUs come first.
func groupGPUs(all []adapter) []gpuDevice {
	var out []gpuDevice
	index := map[string]int{}
	for _, a := range all {
		if a.software {
			continue
		}
		// NVML and the AMD driver report physical cards, not DXGI adapters, so
		// cards of one kind are one group.
		var key string
		switch a.vendor {
		case vendorNVIDIA:
			key = "nvidia"
		case vendorAMD:
			key = fmt.Sprintf("%04x:%04x", a.vendor, a.device)
		default:
			key = fmt.Sprintf("%04x:%04x:%08x:%02x", a.vendor, a.device, a.subsystem, a.revision)
		}
		i, ok := index[key]
		if !ok {
			i = len(out)
			index[key] = i
			out = append(out, gpuDevice{key: key, name: a.name, vendor: a.vendor, device: a.device, integrated: integrated(a)})
		}
		out[i].luids = append(out[i].luids, fmt.Sprintf("0x%08x_0x%08x_", uint32(a.high), a.low))
	}
	known := func(d gpuDevice) bool {
		return d.vendor == vendorNVIDIA || d.vendor == vendorAMD || d.vendor == vendorIntel
	}
	if slices.ContainsFunc(out, known) {
		out = slices.DeleteFunc(out, func(d gpuDevice) bool { return !known(d) })
	}
	sort.SliceStable(out, func(i, j int) bool { return !out[i].integrated && out[j].integrated })
	return out
}

var (
	// AMD names integrated GPUs "... Graphics" or with a three-digit mobile
	// number such as 780M. Discrete mobile cards have four digits (7600M).
	amdIntegrated = regexp.MustCompile(`(?i)graphics|\b\d{3}m\b`)
	// Intel's cards are A770, B580, A370M or Pro B60; its integrated GPUs are
	// named UHD, Iris Xe, Arc Graphics or Arc 140V.
	intelDiscrete = regexp.MustCompile(`(?i)\b[a-z]\d{2,3}m?\b|xe max`)
)

// integrated guesses from the adapter description: an integrated GPU has little
// memory of its own, but drivers may report a large share of system memory as
// dedicated, so the name counts too.
func integrated(a adapter) bool {
	switch a.vendor {
	case vendorIntel:
		return a.dedicated < 2<<30 || !intelDiscrete.MatchString(a.name)
	case vendorAMD:
		return a.dedicated < 2<<30 || amdIntegrated.MatchString(a.name)
	}
	return false
}

// AMD Display Library layouts (atiadlxx.dll).
const (
	adlAdapterSize   = 1572 // AdapterInfo on Windows
	adlSensors       = 256  // entries in ADLPMLogDataOutput
	adlASICPower     = 23
	adlBoardPower    = 73
	adlPMLogDataSize = 4 + 8*adlSensors
)

type adlGPU struct {
	indices []int32 // ADL has one adapter index per display output
	device  uint32
}

var adlPCI = regexp.MustCompile(`VEN_1002&DEV_([0-9A-Fa-f]{4})`)

// adlGPUs lists physical AMD GPUs from AdapterInfo records. ADL has one record
// per display output, so records at the same bus position are one GPU. Its
// VendorID field is unreliable on Windows; the UDID text is used instead.
func adlGPUs(b []byte) []adlGPU {
	var out []adlGPU
	seen := map[[2]uint32]int{}
	for ; len(b) >= adlAdapterSize; b = b[adlAdapterSize:] {
		match := adlPCI.FindStringSubmatch(cstring(b[8:264]))
		if match == nil {
			continue
		}
		position := [2]uint32{le.Uint32(b[264:]), le.Uint32(b[268:])}
		i, ok := seen[position]
		if !ok {
			device, _ := strconv.ParseUint(match[1], 16, 32)
			i = len(out)
			seen[position] = i
			out = append(out, adlGPU{device: uint32(device)})
		}
		out[i].indices = append(out[i].indices, int32(le.Uint32(b[4:])))
	}
	return out
}

// adlPower reads board power, else chip power, from ADLPMLogDataOutput. NVML
// also reports the whole board.
func adlPower(b []byte) *float64 {
	if len(b) < adlPMLogDataSize {
		return nil
	}
	for _, sensor := range []int{adlBoardPower, adlASICPower} {
		supported, w := le.Uint32(b[4+8*sensor:]), int32(le.Uint32(b[8+8*sensor:]))
		if supported != 0 && w > 0 && w <= 2500 {
			return number(float64(w))
		}
	}
	return nil
}

// matchAMD picks the driver's GPUs behind a DXGI group: those with the same PCI
// device id, or the only one there is.
func matchAMD(list []adlGPU, device uint32, only bool) []adlGPU {
	var found []adlGPU
	for _, g := range list {
		if g.device == device {
			found = append(found, g)
		}
	}
	if len(found) == 0 && len(list) == 1 && only {
		return list
	}
	return found
}

type engineRate struct {
	pid  uint32
	luid string
	rate float64
	ok   bool
}

// gpuUsage sums engine rates per process for each GPU. Rows of adapters that are
// not listed (software renderers, NPUs) are ignored. A GPU without any row gets a
// nil map. With no adapter list, every LUID is treated as a GPU of its own.
func gpuUsage(rows []engineRate, gpus []gpuDevice) ([]gpuDevice, []map[uint32]float64) {
	if len(gpus) == 0 {
		seen := map[string]bool{}
		for _, r := range rows {
			if !seen[r.luid] {
				seen[r.luid] = true
				gpus = append(gpus, gpuDevice{key: r.luid, name: "GPU", luids: []string{r.luid}})
			}
		}
		slices.SortFunc(gpus, func(a, b gpuDevice) int { return strings.Compare(a.key, b.key) })
	}
	util := make([]map[uint32]float64, len(gpus))
	for _, r := range rows {
		i := slices.IndexFunc(gpus, func(g gpuDevice) bool {
			return slices.ContainsFunc(g.luids, func(l string) bool { return strings.HasPrefix(r.luid, l) })
		})
		if i < 0 {
			continue
		}
		if util[i] == nil {
			util[i] = map[uint32]float64{}
		}
		if r.ok && r.rate >= 0 && r.rate <= 100.01 {
			util[i][r.pid] += r.rate
		}
	}
	return gpus, util
}

// meterPowers picks the processor package and integrated GPU readings (watts)
// out of the "Energy Meter" instances (milliwatts). Core, DRAM and per-core
// channels are parts of the package and are not added again.
func meterPowers(mw map[string]float64) (pkg, igpu *float64) {
	var apu *float64
	for name, v := range mw {
		if !(v >= 0 && v <= 2500000) {
			continue
		}
		switch n := strings.ToUpper(name); {
		case strings.HasPrefix(n, "RAPL_PACKAGE") && strings.HasSuffix(n, "_PKG"):
			if v > 0 {
				pkg = plus(pkg, number(v/1000))
			}
		case strings.HasPrefix(n, "RAPL_PACKAGE") && strings.HasSuffix(n, "_PP1"):
			igpu = plus(igpu, number(v/1000))
		case n == "APU POWER":
			if v > 0 {
				apu = number(v / 1000)
			}
		}
	}
	if pkg == nil {
		pkg = apu
	}
	return pkg, igpu
}
