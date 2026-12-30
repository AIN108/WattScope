package main

import (
	"encoding/json"
	"math"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func check(t *testing.T, got *float64, want float64) {
	t.Helper()
	if got == nil || math.IsNaN(*got) || math.Abs(*got-want) > 1e-8 {
		t.Fatalf("got %v (missing=%t), want %v", value(got), got == nil, want)
	}
}
func fixture(i int) sample {
	n := uint64(i)
	return sample{t: time.Unix(int64(i), 0), total: 1000 * n, idle: 500 * n, proc: map[uint32]process{
		1: {"Browser.exe", 1, n * 100, 0}, 2: {"browser.exe", 2, n * 100, 0}, 3: {"game.exe", 3, n * 300, 0}},
		gpus:     []gpuReading{{key: "g", power: number(120), util: map[uint32]float64{1: 10, 3: 90}}},
		cpuPower: number(60)}
}
func newTestMeter() meter { return meter{cfg: Config{CPUIdle: number(10), GPUIdle: number(20)}} }
func TestAllocation(t *testing.T) {
	m := newTestMeter()
	m.update(fixture(1))
	s := m.update(fixture(2))
	check(t, s.W, 150)
	check(t, s.Unassigned, 0)
	if len(s.Rows) != 2 || s.Rows[1].Count != 2 {
		t.Fatal("grouping")
	}
	check(t, s.Rows[0].CPUW, 30)
	check(t, s.Rows[0].GPUW, 90)
	check(t, s.Rows[1].W, 30)
	check(t, s.Wh, 150./3600)
	for i := 3; i <= 3601; i++ {
		s = m.update(fixture(i))
	}
	check(t, s.Wh, 150)
	check(t, s.Rows[0].Wh, 120)
	if len(s.History) != 61 {
		t.Fatal("history")
	}
}
func TestSleepAndReuse(t *testing.T) {
	m := newTestMeter()
	m.update(fixture(1))
	m.update(fixture(2))
	s := m.update(fixture(100))
	if s.Ready {
		t.Fatal("sleep charged")
	}
	f := fixture(101)
	f.proc[3] = process{"new", 400, 999999, 0}
	s = m.update(f)
	check(t, s.W, 30)
	check(t, s.Unassigned, 120)
	check(t, s.Wh, 180./3600)
	if len(s.Rows) != 3 {
		t.Fatal("lost closed app")
	}
}
func TestSensorLoss(t *testing.T) {
	m := newTestMeter()
	m.update(fixture(1))
	f := fixture(2)
	f.gpus[0].util = nil // GPU counters unreadable
	f.cpuPower = nil
	s := m.update(f)
	if s.W != nil || s.Rows[0].W != nil {
		t.Fatal("missing reported as measured")
	}
	check(t, s.Unassigned, 100)
	f = fixture(3)
	f.gpus[0].power = nil
	s = m.update(f)
	check(t, s.W, 50)
	if s.Rows[0].GPUW != nil {
		t.Fatal("fake GPU estimate")
	}
}
func TestManual(t *testing.T) {
	m := meter{cfg: Config{CPUModel: 100, GPUModel: 200}}
	m.update(fixture(1))
	f := fixture(2)
	f.gpus[0].util[4] = 100
	f.gpus[0].power = nil
	f.cpuPower = nil
	s := m.update(f)
	check(t, s.W, 150)
	check(t, s.Unassigned, 100)
}
func TestUnconfigured(t *testing.T) {
	m := meter{}
	m.update(fixture(1))
	s := m.update(fixture(2))
	if s.W != nil || s.Wh != nil || s.Rows[0].W != nil {
		t.Fatal("invented power")
	}
}
func TestSM2(t *testing.T) {
	b := make([]byte, 48+2*460)
	copy(b, "HWiS")
	le.PutUint32(b[32:], 48)
	le.PutUint32(b[36:], 460)
	le.PutUint32(b[40:], 2)
	for i, k := range []string{"CPU Package Power", "GPU Power"} {
		x := b[48+i*460:]
		le.PutUint32(x, 5)
		copy(x[12:], k)
		x[268] = 'W'
		le.PutUint64(x[284:], math.Float64bits(36+float64(i)))
	}
	cpu, gpu := powers(b)
	check(t, cpu, 36)
	check(t, gpu, 37)
	for i := range b {
		if c, g := powers(b[:i]); c != nil || g != nil {
			t.Fatal("truncated")
		}
	}
	copy(b, "DEAD")
	if c, _ := powers(b); c != nil {
		t.Fatal("stale")
	}
}
func TestEngine(t *testing.T) {
	id, l, ok := engineID("pid_42_luid_0x00000000_0x0000abcd_phys_0_eng_1_engtype_3D")
	if id != 42 || l != "0x00000000_0x0000abcd_0" || !ok {
		t.Fatal("engine key")
	}
}
func TestServer(t *testing.T) {
	a := &app{host: "127.0.0.1:1234", key: "test", demo: true}
	call := func(path, method, token, origin, body string, want int) {
		t.Helper()
		r := httptest.NewRequest(method, "http://"+a.host+path, strings.NewReader(body))
		r.Header.Set("Origin", origin)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s got %d, want %d", path, w.Code, want)
		}
		if path == "/status" && want == 200 && !json.Valid(w.Body.Bytes()) {
			t.Fatal("invalid response")
		}
	}
	call("/status", "GET", "", "", "", 403)
	call("/status", "GET", "test", "", "", 200)
	call("/quit", "POST", "test", "https://other.invalid", "", 403)
	call("/settings", "POST", "test", "", "null", 400)
	call("/settings", "POST", "test", "", `{"CPUIdle":-1}`, 400)
	call("/settings", "POST", "test", "", `{"CPUModel":110}`, 204)
	if a.m.cfg.CPUModel != 110 {
		t.Fatal("config")
	}
	call("/pause", "POST", "test", "", "", 204)
	if !a.state.Paused {
		t.Fatal("not paused")
	}
	call("/resume", "POST", "test", "", "", 204)
	if a.state.Paused {
		t.Fatal("not resumed")
	}
}
