package main

import (
	"math"
	"sort"
	"strings"
	"time"
)

// All rates use the actual sample interval. Missing sensors stay null in JSON.
type Config struct {
	CPUIdle, GPUIdle   *float64
	CPUModel, GPUModel float64 // optional incremental W at full load
}

func (c Config) valid() bool {
	for _, v := range []*float64{c.CPUIdle, c.GPUIdle, &c.CPUModel, &c.GPUModel} {
		if v != nil && !(*v >= 0 && *v <= 2500) {
			return false
		}
	}
	return true
}

type process struct {
	name           string
	created, ticks uint64
	cycles         uint64 // 0 when unavailable
}
type sample struct {
	t                        time.Time
	proc                     map[uint32]process
	total, idle              uint64
	gpu                      map[uint32]float64 // sum of per-engine percentage points
	gpuValid                 bool
	cpuPower, gpuPower       *float64
	gpuName, gpuSource, note string
	cpuSource                string
}
type Row struct {
	Name              string
	Count             int
	CPU, GPU          float64
	CPUW, GPUW, W, Wh *float64
}
type Point struct {
	T        int64
	CPU, GPU *float64
}
type Snapshot struct {
	Config                                                      Config
	T                                                           int64
	Seconds                                                     float64
	CPU, GPU, CPUW, GPUW, W, Wh, CPUExtra, GPUExtra, Unassigned *float64
	CPUBase, GPUBase                                            *float64 // idle power in use
	CPUAuto, GPUAuto                                            bool     // baseline was estimated
	GPUName, GPUSource, Note                                    string
	CPUSource                                                   string
	Rows                                                        []Row
	History                                                     []Point
	Ready, Engines, Paused                                      bool
}
type meter struct {
	cfg     Config
	prev    sample
	seconds float64
	energy  map[string]float64
	history []Point
	rows    []Row
	names   map[string]string
	auto    baselines // kept across resets: it describes the hardware
}

func number(x float64) *float64 { return &x }
func value(x *float64) float64 {
	if x == nil {
		return 0
	}
	return *x
}
func plus(a, b *float64) *float64 {
	if a == nil && b == nil {
		return nil
	}
	return number(value(a) + value(b))
}
func increment(w, idle *float64, model, load float64, available bool) *float64 {
	if model > 0 {
		if available {
			return number(model * math.Min(1, math.Max(0, load/100)))
		}
		return nil
	}
	if w == nil || idle == nil {
		return nil
	}
	return number(math.Max(0, *w-*idle))
}

// same reports whether both records belong to one running process.
func same(before, now process) bool {
	return before.created == now.created && before.ticks <= now.ticks
}
func cycleDelta(before, now process) uint64 {
	if now.cycles < before.cycles {
		return 0
	}
	return now.cycles - before.cycles
}
func (m *meter) update(s sample) Snapshot {
	old := m.prev
	m.prev = s
	out := Snapshot{Config: m.cfg, T: s.t.UnixMilli(), CPUW: s.cpuPower, GPUW: s.gpuPower, GPUName: s.gpuName, GPUSource: s.gpuSource, CPUSource: s.cpuSource, Note: s.note, Seconds: m.seconds, Engines: s.gpuValid}
	dt := s.t.Sub(old.t).Seconds()
	if m.energy == nil {
		m.energy, m.names = make(map[string]float64), make(map[string]string)
	}
	if dt <= 0 || dt > 4 || s.total <= old.total || old.proc == nil || s.proc == nil || s.idle < old.idle {
		m.history = nil
		out.CPUBase, out.CPUAuto = idleFor(m.cfg.CPUIdle, m.auto.cpu)
		out.GPUBase, out.GPUAuto = idleFor(m.cfg.GPUIdle, m.auto.gpu)
		if !old.t.IsZero() && out.Note == "" {
			out.Note = "측정 간격이 끊겨 해당 구간을 제외했습니다."
		}
		m.carry(&out)
		return out
	}
	out.Ready = true
	capacity := float64(s.total - old.total)
	busy := math.Max(0, 100-100*float64(s.idle-old.idle)/capacity)
	out.CPU = number(busy)
	groups := map[string]*Row{}
	cpuSum, gpuSum := 0., 0.
	for _, g := range s.gpu {
		gpuSum += g
	}
	if s.gpuValid {
		out.GPU = number(gpuSum)
	}
	// Clock ticks (15.6 ms) decide how much CPU time belongs to processes. Cycle
	// counts, taken at every context switch, decide the split between them, so
	// that short bursts between ticks are not lost.
	var ticks, cycles uint64
	for id, p := range s.proc {
		if before, ok := old.proc[id]; id != 0 && ok && same(before, p) {
			ticks += p.ticks - before.ticks
			cycles += cycleDelta(before, p)
		}
	}
	charged := 100 * float64(ticks) / capacity
	for id, p := range s.proc {
		if id == 0 {
			continue
		}
		key := strings.ToLower(p.name)
		r := groups[key]
		if r == nil {
			r = &Row{Name: p.name}
			groups[key] = r
		}
		r.Count++
		if before, ok := old.proc[id]; ok && same(before, p) {
			u := 100 * float64(p.ticks-before.ticks) / capacity
			if cycles > 0 {
				u = charged * float64(cycleDelta(before, p)) / float64(cycles)
			}
			r.CPU += u
			cpuSum += u
			if s.gpuValid {
				r.GPU += s.gpu[id]
			}
		}
	}
	if s.cpuPower != nil && busy <= quietCPU {
		m.auto.cpu.observe(*s.cpuPower)
	}
	if s.gpuPower != nil && s.gpuValid && gpuSum <= quietGPU {
		m.auto.gpu.observe(*s.gpuPower)
	}
	out.CPUBase, out.CPUAuto = idleFor(m.cfg.CPUIdle, m.auto.cpu)
	out.GPUBase, out.GPUAuto = idleFor(m.cfg.GPUIdle, m.auto.gpu)
	out.CPUExtra = increment(s.cpuPower, out.CPUBase, m.cfg.CPUModel, busy, true)
	out.GPUExtra = increment(s.gpuPower, out.GPUBase, m.cfg.GPUModel, gpuSum, s.gpuValid)
	extra := plus(out.CPUExtra, out.GPUExtra)
	if out.CPUExtra != nil || (out.GPUExtra != nil && s.gpuValid) {
		out.W = number(0)
	}
	m.seconds += dt
	out.Seconds = m.seconds
	for key, r := range groups {
		if out.CPUExtra != nil {
			r.CPUW = number(0)
			if den := math.Max(cpuSum, busy); den > 0 {
				r.CPUW = number(*out.CPUExtra * r.CPU / den)
			}
		}
		if out.GPUExtra != nil && s.gpuValid {
			r.GPUW = number(0)
			if gpuSum > 0 {
				r.GPUW = number(*out.GPUExtra * r.GPU / gpuSum)
			}
		}
		r.W = plus(r.CPUW, r.GPUW)
		if r.W != nil {
			*out.W += *r.W
			if *r.W > 0 {
				m.energy[key] += *r.W * dt / 3600
				m.names[key] = r.Name
			}
		}
	}
	if extra != nil {
		out.Unassigned = number(math.Max(0, *extra-value(out.W)))
	}
	for name, wh := range m.energy {
		if groups[name] == nil {
			groups[name] = &Row{Name: m.names[name]}
		}
		groups[name].Wh = number(wh)
		out.Wh = plus(out.Wh, number(wh))
	}
	if out.W != nil && out.Wh == nil {
		out.Wh = number(0)
	}
	for _, r := range groups {
		if r.Wh == nil && r.W != nil {
			r.Wh = number(0)
		}
		out.Rows = append(out.Rows, *r)
	}
	sort.Slice(out.Rows, func(i, j int) bool {
		a, b := out.Rows[i], out.Rows[j]
		if value(a.W) != value(b.W) {
			return value(a.W) > value(b.W)
		}
		if a.CPU+a.GPU != b.CPU+b.GPU {
			return a.CPU+a.GPU > b.CPU+b.GPU
		}
		return a.Name < b.Name
	})
	m.rows = out.Rows
	m.history = append(m.history, Point{s.t.UnixMilli(), out.CPUExtra, out.GPUExtra})
	for len(m.history) > 0 && m.history[0].T < out.T-60000 {
		m.history = m.history[1:]
	}
	out.History = append([]Point(nil), m.history...)
	return out
}

// carry keeps the last list and accumulated energy in a snapshot that has no new
// measurement. Current rates are left empty.
func (m *meter) carry(out *Snapshot) {
	for _, r := range m.rows {
		r.CPU, r.GPU = 0, 0
		r.CPUW, r.GPUW, r.W = nil, nil, nil
		out.Rows = append(out.Rows, r)
	}
	for _, wh := range m.energy {
		out.Wh = plus(out.Wh, number(wh))
	}
}
