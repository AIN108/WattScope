package main

import (
	"math"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCPULabelPriority(t *testing.T) {
	read := func(labels ...string) *float64 {
		b := make([]byte, 48+len(labels)*460)
		copy(b, "HWiS")
		le.PutUint32(b[32:], 48)
		le.PutUint32(b[36:], 460)
		le.PutUint32(b[40:], uint32(len(labels)))
		for i, k := range labels {
			x := b[48+i*460:]
			le.PutUint32(x, 5)
			copy(x[12:], k)
			x[268] = 'W'
			le.PutUint64(x[284:], math.Float64bits(float64(40+i)))
		}
		cpu, _ := powers(b)
		return cpu
	}
	plain, smu := "CPU Package Power", "CPU Package Power (SMU)"
	check(t, read(smu, plain), 41)
	check(t, read(smu), 40)
	if read(plain, plain) != nil || read(smu, smu) != nil {
		t.Fatal("ambiguous reading used")
	}
}
func TestPauseSurvivesReset(t *testing.T) {
	a := &app{host: "h", key: "k", demo: true}
	a.state.Paused = true
	for path, body := range map[string]string{"/reset": "", "/settings": "{}"} {
		r := httptest.NewRequest("POST", "http://h"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer k")
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != 204 || !a.state.Paused {
			t.Fatal(path, w.Code, a.state.Paused)
		}
	}
}
func TestGapKeepsTotals(t *testing.T) {
	m := newTestMeter()
	m.update(fixture(1))
	m.update(fixture(2))
	for _, s := range []Snapshot{m.update(fixture(100)), m.update(sample{t: fixture(101).t})} {
		if s.Ready || s.W != nil || len(s.Rows) != 2 || s.Rows[0].W != nil || s.Rows[0].Count == 0 {
			t.Fatal("rows lost or rates kept", s.Rows)
		}
		check(t, s.Wh, 150./3600)
		check(t, s.Rows[0].Wh, 120./3600)
	}
}
func TestClosedName(t *testing.T) {
	m := newTestMeter()
	for i := 1; i <= 2; i++ {
		f := fixture(i)
		p := f.proc[3]
		p.name = "Game.exe"
		f.proc[3] = p
		m.update(f)
	}
	f := fixture(3)
	delete(f.proc, 3)
	for _, r := range m.update(f).Rows {
		if r.Count == 0 && r.Name == "Game.exe" {
			return
		}
	}
	t.Fatal("original name lost")
}
