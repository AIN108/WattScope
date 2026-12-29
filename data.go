package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"slices"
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
	vendor, low uint32
	high        int32
	software    bool
}

// targetAdapters returns the engineID LUID prefixes of the GPU whose power is
// read: the NVIDIA adapter, else the only hardware adapter, else none (unknown).
// Windows can list one card more than once; when NVML reports a single device
// (oneNVIDIA), every NVIDIA entry belongs to it.
func targetAdapters(all []adapter, oneNVIDIA bool) []string {
	var hardware, nvidia []adapter
	for _, a := range all {
		if a.software {
			continue
		}
		hardware = append(hardware, a)
		if a.vendor == 0x10de {
			nvidia = append(nvidia, a)
		}
	}
	if len(nvidia) == 1 || len(nvidia) > 1 && oneNVIDIA {
		hardware = nvidia
	} else if len(hardware) != 1 {
		return nil
	}
	var out []string
	for _, a := range hardware {
		out = append(out, fmt.Sprintf("0x%08x_0x%08x_", uint32(a.high), a.low))
	}
	return out
}

type engineRate struct {
	pid  uint32
	luid string
	rate float64
	ok   bool
}

// gpuUsage sums engine rates per process for the target GPU. Without a target it
// accepts a single adapter only; matched is false when the target has no rows.
func gpuUsage(rows []engineRate, targets []string) (util map[uint32]float64, matched, mixed bool) {
	util = map[uint32]float64{}
	seen := ""
	for _, r := range rows {
		if len(targets) > 0 {
			if !slices.ContainsFunc(targets, func(t string) bool { return strings.HasPrefix(r.luid, t) }) {
				continue
			}
		} else if seen != "" && seen != r.luid {
			return nil, false, true
		}
		seen, matched = r.luid, true
		if r.ok && r.rate >= 0 && r.rate <= 100.01 {
			util[r.pid] += r.rate
		}
	}
	return util, matched, false
}
