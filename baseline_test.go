package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func quietSample(i int, cpu float64) sample {
	f := fixture(i)
	f.total, f.idle = 1000*uint64(i), 950*uint64(i) // 5% busy
	f.proc = map[uint32]process{3: {"game.exe", 3, 40 * uint64(i), 40 * uint64(i)}}
	f.gpus = []gpuReading{{key: "g", power: number(20), util: map[uint32]float64{3: 1}}}
	f.cpuPower = number(cpu)
	return f
}

func TestAutoBaseline(t *testing.T) {
	m := meter{}
	i := 1
	var s Snapshot
	feed := func(n int, cpu float64) {
		for ; n > 0; n-- {
			s = m.update(quietSample(i, cpu))
			i++
		}
	}
	feed(quietWarmup, 30) // one of these only primes the meter
	if s.CPUBase != nil || s.W != nil {
		t.Fatal("estimated before warm-up", value(s.CPUBase))
	}
	feed(1, 30)
	check(t, s.CPUBase, 30)
	check(t, s.GPUs[0].Base, 20)
	if !s.CPUAuto || !s.GPUs[0].Auto || s.W == nil {
		t.Fatal("automatic baseline not applied")
	}
	feed(10, 12) // calmer period lowers it
	check(t, s.CPUBase, 12)
	feed(30, 50) // a later rise does not raise it
	check(t, s.CPUBase, 12)
	check(t, s.CPUExtra, 38)
}

func TestBusySamplesAreIgnored(t *testing.T) {
	m := meter{}
	var s Snapshot
	for i := 1; i <= 3*quietWarmup; i++ {
		s = m.update(fixture(i)) // 50% CPU, 100 GPU
	}
	if s.CPUBase != nil || s.GPUs[0].Base != nil {
		t.Fatal("busy samples used as idle")
	}
}

func TestUserValueWinsAndEstimateSurvivesReset(t *testing.T) {
	a := &app{host: "h", key: "k", demo: true}
	for i := 1; i <= quietWarmup+1; i++ {
		a.state = a.m.update(quietSample(i, 25))
	}
	resetRequest(t, a, "/settings", `{"CPUIdle":40}`)
	a.m.update(quietSample(100, 25))
	s := a.m.update(quietSample(101, 25))
	check(t, s.CPUBase, 40)
	if s.CPUAuto {
		t.Fatal("user value reported as automatic")
	}
	resetRequest(t, a, "/settings", `{}`)
	a.m.update(quietSample(200, 25))
	s = a.m.update(quietSample(201, 25))
	check(t, s.CPUBase, 25)
	resetRequest(t, a, "/reset", "")
	check(t, a.m.auto["cpu"].w, 25)
}

func resetRequest(t *testing.T, a *app, path, body string) {
	t.Helper()
	r := httptest.NewRequest("POST", "http://h"+path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer k")
	w := httptest.NewRecorder()
	a.ServeHTTP(w, r)
	if w.Code != 204 {
		t.Fatal(path, w.Code)
	}
}
