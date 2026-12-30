package main

import (
	"sort"
	"time"
)

// An interval is one measurement the user starts and stops around a task, in
// the manner of perf stat or CodeCarbon.
type interval struct {
	active            bool
	start, end        time.Time
	seconds, wh, peak float64
	measured          bool    // some power was known
	total             float64 // Wh of processor and GPUs, idle included
	partial           bool    // the processor was not read in every sample
	energy            map[string]float64
	ids               map[string]Row
	full, left        *float64 // battery Wh at the first and last sample
	plugged           bool     // the battery numbers no longer mean consumption
}

type IntervalRow struct {
	Name, Title string
	Wh          float64
}

// Interval is the report of the current or last measurement.
type Interval struct {
	Active          bool
	Start, End      int64
	Seconds         float64
	Wh, AvgW, PeakW *float64
	TotalWh         *float64 // processor and GPUs, idle included
	BatteryWh       *float64 // drop of the battery charge: the whole PC
	Rows            []IntervalRow
}

// The battery charge is reported in coarse steps.
const batteryInterval = 60 // seconds

func (m *meter) startInterval(now time.Time) {
	m.span = &interval{active: true, start: now, energy: map[string]float64{}, ids: map[string]Row{}}
}

func (m *meter) stopInterval(now time.Time) {
	if m.span != nil && m.span.active {
		m.span.active, m.span.end = false, now
	}
}

// measure adds one sample of dt seconds to a running interval.
func (m *meter) measure(s sample, out *Snapshot, dt float64) {
	v := m.span
	if v == nil || !v.active {
		return
	}
	v.seconds += dt
	if s.cpuPower == nil {
		v.partial = true
	} else {
		watts := *s.cpuPower
		for _, g := range s.gpus {
			if !g.integrated {
				watts += value(g.power)
			}
		}
		v.total += watts * dt / 3600
	}
	if out.W != nil {
		v.measured = true
		v.wh += *out.W * dt / 3600
		v.peak = max(v.peak, *out.W)
	}
	for _, r := range out.Rows {
		if r.W != nil && *r.W > 0 {
			v.energy[r.Key] += *r.W * dt / 3600
			v.ids[r.Key] = r
		}
	}
	if s.pack == nil || !s.pack.discharging {
		v.plugged = true
		return
	}
	if v.full == nil {
		v.full = number(s.pack.remaining)
	}
	v.left = number(s.pack.remaining)
}

func (m *meter) report() *Interval {
	v := m.span
	if v == nil {
		return nil
	}
	out := &Interval{Active: v.active, Start: v.start.UnixMilli(), Seconds: v.seconds, Rows: []IntervalRow{}}
	if !v.active {
		out.End = v.end.UnixMilli()
	}
	if v.measured && v.seconds > 0 {
		out.Wh, out.PeakW = number(v.wh), number(v.peak)
		out.AvgW = number(v.wh * 3600 / v.seconds)
	}
	if !v.partial && v.seconds > 0 {
		out.TotalWh = number(v.total)
	}
	if !v.plugged && v.full != nil && v.seconds >= batteryInterval && *v.full > *v.left {
		out.BatteryWh = number(*v.full - *v.left)
	}
	for key, wh := range v.energy {
		out.Rows = append(out.Rows, IntervalRow{v.ids[key].Name, v.ids[key].Title, wh})
	}
	sort.Slice(out.Rows, func(i, j int) bool {
		a, b := out.Rows[i], out.Rows[j]
		if a.Wh != b.Wh {
			return a.Wh > b.Wh
		}
		return a.Name+a.Title < b.Name+b.Title
	})
	return out
}
