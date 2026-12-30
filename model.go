package main

import (
	"math"
	"slices"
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

// gpuReading is one physical GPU at one moment.
type gpuReading struct {
	key, name, source string
	power             *float64           // nil when nothing reports it
	util              map[uint32]float64 // per process, sum of engine percentage points
	integrated        bool               // its power is part of cpuPower
	inseparable       bool               // never take a reading from a sensor program
}
type sample struct {
	t               time.Time
	proc            map[uint32]process
	total, idle     uint64
	gpus            []gpuReading // empty when GPU counters are unavailable
	cpuPower        *float64     // processor package, integrated GPU included
	cpuSource, note string
	battery         bool // idle power differs on battery
	labels          map[uint32]label
	pack            *batteryPack // nil without a battery
}

// GPUState is one GPU as the dashboard shows it.
type GPUState struct {
	Name, Source     string
	W, Base          *float64
	Auto, Integrated bool
}
type Row struct {
	Name, Title, Key  string // Key is the same from one sample to the next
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
	CPUBase                                                     *float64 // idle power in use
	CPUAuto                                                     bool     // CPUBase was estimated
	GPUs                                                        []GPUState
	Note, CPUSource                                             string
	Rows                                                        []Row
	History                                                     []Point
	Ready, Engines, Paused                                      bool
	Battery                                                     *BatteryState
	Interval                                                    *Interval
}
type meter struct {
	cfg     Config
	prev    sample
	seconds float64
	energy  map[string]float64
	history []Point
	rows    []Row
	ids     map[string]Row       // name and title of each key with energy
	auto    map[string]*baseline // kept across resets: it describes the hardware
	drain   []drain
	span    *interval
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

// cpuPool is the package power without an integrated GPU that is metered on its
// own; that part is allocated by GPU activity instead.
func cpuPool(s sample) *float64 {
	w := s.cpuPower
	for _, g := range s.gpus {
		if g.integrated && g.power != nil && w != nil {
			w = number(math.Max(0, *w-*g.power))
		}
	}
	return w
}

func hasCounters(s sample) bool {
	return slices.ContainsFunc(s.gpus, func(g gpuReading) bool { return g.util != nil })
}

// primaryGPU takes the manual settings and calibration: the first GPU with a
// power reading (discrete GPUs are listed first), else the first one.
func primaryGPU(s sample) int {
	for i, g := range s.gpus {
		if g.power != nil {
			return i
		}
	}
	if len(s.gpus) > 0 {
		return 0
	}
	return -1
}

// idleState returns the automatic baseline of one component. Power on battery and
// on mains differs, so each has its own.
func (m *meter) idleState(s sample, part string) *baseline {
	if s.battery {
		part += " (battery)"
	}
	if m.auto == nil {
		m.auto = map[string]*baseline{}
	}
	if m.auto[part] == nil {
		m.auto[part] = &baseline{}
	}
	return m.auto[part]
}

// describe fills in the sensor readings and idle baselines of a snapshot.
func (m *meter) describe(s sample, out *Snapshot) {
	out.CPUW, out.CPUSource = cpuPool(s), s.cpuSource
	out.CPUBase, out.CPUAuto = idleFor(m.cfg.CPUIdle, *m.idleState(s, "cpu"))
	primary := primaryGPU(s)
	for i, g := range s.gpus {
		var set *float64
		if i == primary {
			set = m.cfg.GPUIdle
			out.GPUW = g.power
		}
		base, auto := idleFor(set, *m.idleState(s, "gpu "+g.key))
		out.GPUs = append(out.GPUs, GPUState{g.name, g.source, g.power, base, auto, g.integrated})
	}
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
	out := Snapshot{Config: m.cfg, T: s.t.UnixMilli(), Note: s.note, Seconds: m.seconds, Engines: hasCounters(s)}
	dt := s.t.Sub(old.t).Seconds()
	if m.energy == nil {
		m.energy, m.ids = make(map[string]float64), make(map[string]Row)
	}
	if dt <= 0 || dt > 4 || s.total <= old.total || old.proc == nil || s.proc == nil || s.idle < old.idle {
		m.history = nil
		if !old.t.IsZero() && out.Note == "" {
			out.Note = "측정 간격이 끊겨 해당 구간을 제외했습니다."
		}
		m.describe(s, &out)
		m.carry(&out)
		out.Battery, out.Interval = m.battery(s), m.report()
		return out
	}
	out.Ready = true
	capacity := float64(s.total - old.total)
	busy := math.Max(0, 100-100*float64(s.idle-old.idle)/capacity)
	out.CPU = number(busy)
	groups := map[string]*Row{}
	perGPU := map[string][]float64{} // activity of one program on each GPU
	cpuSum := 0.
	gpuSum := make([]float64, len(s.gpus))
	allGPUs := 0.
	for i, g := range s.gpus {
		for _, u := range g.util {
			gpuSum[i] += u
		}
		allGPUs += gpuSum[i]
	}
	if out.Engines {
		out.GPU = number(allGPUs)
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
		key, l := strings.ToLower(p.name), s.labels[id]
		if l.group != "" {
			key += "|" + l.group // "|" cannot appear in a file name
		}
		r := groups[key]
		if r == nil {
			r = &Row{Name: p.name, Key: key}
			groups[key] = r
			perGPU[key] = make([]float64, len(s.gpus))
		}
		if l.title != "" && (r.Title == "" || l.title < r.Title) {
			r.Title = l.title // the same one whatever the map order
		}
		r.Count++
		if before, ok := old.proc[id]; ok && same(before, p) {
			u := 100 * float64(p.ticks-before.ticks) / capacity
			if cycles > 0 {
				u = charged * float64(cycleDelta(before, p)) / float64(cycles)
			}
			r.CPU += u
			cpuSum += u
			for i, g := range s.gpus {
				perGPU[key][i] += g.util[id]
				r.GPU += g.util[id]
			}
		}
	}
	cpu := cpuPool(s)
	if cpu != nil && busy <= quietCPU {
		m.idleState(s, "cpu").observe(*cpu)
	}
	for i, g := range s.gpus {
		if g.power != nil && g.util != nil && gpuSum[i] <= quietGPU {
			m.idleState(s, "gpu "+g.key).observe(*g.power)
		}
	}
	m.describe(s, &out)
	out.CPUExtra = increment(cpu, out.CPUBase, m.cfg.CPUModel, busy, true)
	gpuExtra := make([]*float64, len(s.gpus))
	primary := primaryGPU(s)
	assignable := false // a GPU has both power and per-process activity
	for i, g := range s.gpus {
		model := 0.
		if i == primary {
			model = m.cfg.GPUModel
		}
		gpuExtra[i] = increment(g.power, out.GPUs[i].Base, model, gpuSum[i], g.util != nil)
		out.GPUExtra = plus(out.GPUExtra, gpuExtra[i])
		assignable = assignable || gpuExtra[i] != nil && g.util != nil
	}
	extra := plus(out.CPUExtra, out.GPUExtra)
	if out.CPUExtra != nil || assignable {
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
		if assignable {
			r.GPUW = number(0)
			for i, x := range gpuExtra {
				if x != nil && gpuSum[i] > 0 {
					*r.GPUW += *x * perGPU[key][i] / gpuSum[i]
				}
			}
		}
		r.W = plus(r.CPUW, r.GPUW)
		if r.W != nil {
			*out.W += *r.W
			if *r.W > 0 {
				m.energy[key] += *r.W * dt / 3600
				m.ids[key] = *r
			}
		}
	}
	if extra != nil {
		out.Unassigned = number(math.Max(0, *extra-value(out.W)))
	}
	for name, wh := range m.energy {
		if groups[name] == nil {
			groups[name] = &Row{Name: m.ids[name].Name, Title: m.ids[name].Title, Key: name}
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
		return a.Key < b.Key
	})
	m.rows = out.Rows
	m.history = append(m.history, Point{s.t.UnixMilli(), out.CPUExtra, out.GPUExtra})
	for len(m.history) > 0 && m.history[0].T < out.T-60000 {
		m.history = m.history[1:]
	}
	out.History = append([]Point(nil), m.history...)
	m.measure(s, &out, dt)
	out.Battery, out.Interval = m.battery(s), m.report()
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
