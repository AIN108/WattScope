package main

import (
	"math"
	"time"
)

// batteryPack is what Windows reports about the battery.
type batteryPack struct {
	discharging, charging bool
	watts                 *float64 // drawn from or pushed into the battery
	remaining             float64  // Wh
	percent               int      // -1 when unknown
}

// parseBattery reads SYSTEM_BATTERY_STATE. Capacities are mWh and the rate mW;
// some firmware reports relative units instead, which are of no use here.
func parseBattery(b []byte) *batteryPack {
	if len(b) < 20 || b[1] == 0 { // BatteryPresent
		return nil
	}
	full, left := le.Uint32(b[8:]), le.Uint32(b[12:])
	if full < 1000 || full > 1<<22 || left > 2*full {
		return nil
	}
	p := &batteryPack{charging: b[2] != 0, discharging: b[3] != 0, remaining: float64(left) / 1000, percent: -1}
	// The rate is signed: negative while discharging on most PCs.
	if rate := int32(le.Uint32(b[16:])); rate != math.MinInt32 {
		if w := math.Abs(float64(rate)) / 1000; w > 0 && w < 500 {
			p.watts = &w
		}
	}
	return p
}

// The battery reports what the whole PC draws. It updates slowly and unevenly,
// so it is averaged over the last half minute.
const (
	drainWindow = 30 * time.Second
	drainReady  = 10 // samples before an average is shown
)

type drain struct {
	t                time.Time
	system           float64
	cpu, gpu         float64
	hasCPU, hasCards bool
}

// BatteryState is the battery as the dashboard shows it. SystemW is the whole
// PC; CPUW is the processor package (integrated GPU included) and GPUW the
// separate GPUs over the same time.
type BatteryState struct {
	Percent                    int
	OnBattery, Charging        bool
	RemainingWh                float64
	SystemW, CPUW, GPUW, Hours *float64
}

func (m *meter) battery(s sample) *BatteryState {
	p := s.pack
	if p == nil {
		m.drain = nil
		return nil
	}
	out := &BatteryState{Percent: p.percent, OnBattery: p.discharging, Charging: p.charging, RemainingWh: p.remaining}
	if !p.discharging {
		m.drain = nil
		return out
	}
	if n := len(m.drain); n > 0 && s.t.Sub(m.drain[n-1].t) > 4*time.Second {
		m.drain = nil // the PC slept or the measurement was paused
	}
	if p.watts != nil {
		d := drain{t: s.t, system: *p.watts}
		if s.cpuPower != nil {
			d.cpu, d.hasCPU = *s.cpuPower, true
		}
		for _, g := range s.gpus {
			if !g.integrated && g.power != nil {
				d.gpu += *g.power
				d.hasCards = true
			}
		}
		m.drain = append(m.drain, d)
	}
	for len(m.drain) > 0 && s.t.Sub(m.drain[0].t) > drainWindow {
		m.drain = m.drain[1:]
	}
	if len(m.drain) < drainReady {
		return out
	}
	var system, cpu, gpu float64
	cpus, cards := 0, 0
	for _, d := range m.drain {
		system += d.system
		cpu += d.cpu
		gpu += d.gpu
		if d.hasCPU {
			cpus++
		}
		if d.hasCards {
			cards++
		}
	}
	n := float64(len(m.drain))
	out.SystemW = number(system / n)
	out.Hours = number(p.remaining / (system / n))
	if cpus == len(m.drain) {
		out.CPUW = number(cpu / n)
	}
	if cards == len(m.drain) {
		out.GPUW = number(gpu / n)
	}
	return out
}
