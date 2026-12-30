package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func lhmTree(sensors string) []byte {
	return []byte(`{"id":0,"Text":"Sensor","Value":"Value","Children":[{"Text":"PC","Children":[{"Text":"CPU","HardwareId":"/intelcpu/0","Children":[{"Text":"Powers","Children":[` + sensors + `]}]}]}]}`)
}

const lhmIntel = `{"Text":"CPU Package","Type":"Power","SensorId":"/intelcpu/0/power/0","Value":"36,5 W","RawValue":"36,5 W","Children":[]}`

func TestLHMParse(t *testing.T) {
	check(t, lhmParse(lhmTree(lhmIntel)).cpu, 36.5)
	check(t, lhmParse(lhmTree(`{"Text":"Package","Type":"Power","SensorId":"/amdcpu/0/power/0","Value":"88.2 W"}`)).cpu, 88.2)
	for _, bad := range []string{
		"",
		lhmIntel + "," + lhmIntel,
		`{"Text":"CPU Cores","Type":"Power","SensorId":"/intelcpu/0/power/1","RawValue":"10.0 W"}`,
		`{"Text":"CPU Package","Type":"Temperature","SensorId":"/intelcpu/0/temperature/0","RawValue":"50.0"}`,
		`{"Text":"CPU Package","Type":"Power","SensorId":"/intelcpu/0/power/0","RawValue":"NaN W"}`,
	} {
		if lhmParse(lhmTree(bad)).cpu != nil {
			t.Fatal("accepted", bad)
		}
	}
	if lhmParse([]byte("<html>")).cpu != nil {
		t.Fatal("accepted html")
	}
}
func TestLHMClient(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "u" || p != "p" {
			w.WriteHeader(401)
			return
		}
		w.Write(lhmTree(lhmIntel))
	}))
	defer s.Close()
	l := newLHM(s.URL)
	if l.read().cpu != nil || l.retry.IsZero() {
		t.Fatal("unauthorized accepted or no backoff")
	}
	l = newLHM(s.URL)
	l.user, l.password = "u", "p"
	check(t, l.read().cpu, 36.5)
}
