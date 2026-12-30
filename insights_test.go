package main

import (
	"math"
	"testing"
	"time"
)

func batteryState(present, discharging bool, full, left uint32, rate int32) []byte {
	b := make([]byte, 32)
	if present {
		b[1] = 1
	}
	if discharging {
		b[3] = 1
	}
	le.PutUint32(b[8:], full)
	le.PutUint32(b[12:], left)
	le.PutUint32(b[16:], uint32(rate))
	return b
}

func TestParseBattery(t *testing.T) {
	p := parseBattery(batteryState(true, true, 60000, 45000, -12500))
	if p == nil || !p.discharging || p.remaining != 45 || p.watts == nil || *p.watts != 12.5 {
		t.Fatalf("discharging: %+v", p)
	}
	for _, rate := range []int32{0, math.MinInt32} { // unknown
		if p := parseBattery(batteryState(true, true, 60000, 45000, rate)); p == nil || p.watts != nil {
			t.Error("rate", rate, p)
		}
	}
	if parseBattery(batteryState(false, false, 60000, 45000, 0)) != nil {
		t.Error("no battery")
	}
	if parseBattery(batteryState(true, true, 100, 80, -10)) != nil {
		t.Error("relative units accepted")
	}
}

func packSample(i int, watts float64, discharging bool) sample {
	s := idleSample(i)
	s.pack = &batteryPack{discharging: discharging, watts: number(watts), remaining: 40 - float64(i)/100, percent: 80}
	s.cpuPower = number(6)
	s.gpus = []gpuReading{{key: "igpu", integrated: true, power: number(1)}, {key: "card", power: number(2)}}
	return s
}

func idleSample(i int) sample {
	n := uint64(i)
	return sample{t: time.Unix(int64(i), 0), total: 1000 * n, idle: 900 * n, proc: map[uint32]process{1: {"a.exe", 1, 100 * n, 100 * n}}}
}

func TestBatteryAverage(t *testing.T) {
	var m meter
	var s Snapshot
	for i := 1; i <= drainReady-1; i++ {
		s = m.update(packSample(i, 10, true))
	}
	if s.Battery == nil || s.Battery.SystemW != nil {
		t.Fatalf("average shown too early: %+v", s.Battery)
	}
	for i := drainReady; i <= 100; i++ {
		s = m.update(packSample(i, 12, true))
	}
	b := s.Battery
	if b.SystemW == nil || math.Abs(*b.SystemW-12) > 1e-9 || math.Abs(*b.Hours-b.RemainingWh/12) > 1e-9 {
		t.Fatalf("average over the last half minute: %+v", b)
	}
	if *b.CPUW != 6 || *b.GPUW != 2 { // the integrated GPU is inside the package
		t.Fatal("breakdown", *b.CPUW, *b.GPUW)
	}
	if s = m.update(packSample(101, 30, false)); s.Battery.SystemW != nil || s.Battery.OnBattery {
		t.Fatal("plugged in: the rate is not consumption", s.Battery)
	}
	if s = m.update(packSample(102, 12, true)); s.Battery.SystemW != nil {
		t.Fatal("the average must start over after plugging in")
	}
}

func TestInterval(t *testing.T) {
	m := meter{cfg: Config{CPUModel: 36}} // 10% load = 3.6 W
	at := func(i int, discharging bool) Snapshot {
		s := packSample(i, 12, discharging)
		s.gpus = nil
		return m.update(s)
	}
	at(1, true)
	at(2, true)
	m.startInterval(time.Unix(2, 0))
	var s Snapshot
	for i := 3; i < 103; i++ {
		s = at(i, true)
	}
	v := s.Interval
	if v == nil || !v.Active || v.Seconds != 100 || len(v.Rows) != 1 || v.Rows[0].Name != "a.exe" {
		t.Fatalf("running: %+v", v)
	}
	if math.Abs(*v.Wh-0.1) > 1e-9 || math.Abs(*v.AvgW-3.6) > 1e-9 || math.Abs(*v.PeakW-3.6) > 1e-9 || math.Abs(*v.TotalWh-6*100./3600) > 1e-9 {
		t.Fatalf("energy: %v %v %v %v", *v.Wh, *v.AvgW, *v.PeakW, *v.TotalWh)
	}
	if v.BatteryWh == nil || math.Abs(*v.BatteryWh-0.99) > 1e-9 {
		t.Fatal("battery drop", v.BatteryWh)
	}
	m.stopInterval(time.Unix(103, 0))
	after := at(103, true).Interval
	if after.Active || after.Seconds != 100 || after.End != 103000 || *after.Wh != *v.Wh {
		t.Fatalf("stopped interval changed: %+v", after)
	}

	m.startInterval(time.Unix(103, 0))
	for i := 104; i < 200; i++ {
		s = at(i, i < 150)
	}
	if s.Interval.BatteryWh != nil {
		t.Fatal("plugged in halfway: the charge no longer measures consumption")
	}
}

// Processes of one executable in different groups get their own rows, and keep
// their names after they exit.
func TestRowsByGroup(t *testing.T) {
	m := meter{cfg: Config{CPUModel: 100}}
	host := func(i int, pids ...uint32) sample {
		n := uint64(i)
		s := sample{t: time.Unix(int64(i), 0), total: 1000 * n, idle: 500 * n, proc: map[uint32]process{}, labels: map[uint32]label{}}
		for _, id := range pids {
			s.proc[id] = process{"svchost.exe", 1, 100 * n, 100 * n}
		}
		s.labels[1] = label{"서비스 호스트: 가", "a"}
		s.labels[2] = label{"서비스 호스트: 나", "b"}
		return s
	}
	m.update(host(1, 1, 2))
	s := m.update(host(2, 1, 2))
	if len(s.Rows) != 2 || s.Rows[0].Key == s.Rows[1].Key || s.Rows[0].Name != "svchost.exe" {
		t.Fatalf("rows %+v", s.Rows)
	}
	s = m.update(host(3, 1))
	for _, r := range s.Rows {
		if r.Key == "svchost.exe|b" && (r.Count != 0 || r.Title != "서비스 호스트: 나" || r.Wh == nil) {
			t.Fatalf("exited group %+v", r)
		}
	}
	if len(s.Rows) != 2 {
		t.Fatalf("rows %+v", s.Rows)
	}
}
