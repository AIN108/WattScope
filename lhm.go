package main

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// LibreHardwareMonitor serves its sensor tree at /data.json (checked against v0.9.6).
type lhmNode struct {
	Text, Type, SensorId, HardwareId, Value, RawValue string
	Children                                          []lhmNode
}

// lhmReadings are the power sensors WattScope uses from the tree.
type lhmReadings struct {
	cpu  *float64 // package power; nil when absent or ambiguous
	gpus []lhmGPU
}
type lhmGPU struct {
	kind, name string // kind is the SensorId category: nvidia, amd, intel, intel-integrated
	w          float64
}

// gpu returns the one reading of a kind, preferring a matching hardware name.
func (r lhmReadings) gpu(kind, name string) *float64 {
	var all, named []float64
	for _, g := range r.gpus {
		if g.kind == kind {
			all = append(all, g.w)
			if strings.EqualFold(g.name, name) {
				named = append(named, g.w)
			}
		}
	}
	if len(named) == 1 {
		return number(named[0])
	}
	if len(all) == 1 {
		return number(all[0])
	}
	return nil
}

func lhmParse(data []byte) lhmReadings {
	var out lhmReadings
	var root lhmNode
	if json.Unmarshal(data, &root) != nil {
		return out
	}
	var cpus []float64
	var walk func(lhmNode, string)
	walk = func(n lhmNode, hardware string) {
		if n.HardwareId != "" {
			hardware = n.Text
		}
		if w, ok := watts(n); ok {
			switch {
			case strings.HasPrefix(n.SensorId, "/intelcpu/") && n.Text == "CPU Package",
				strings.HasPrefix(n.SensorId, "/amdcpu/") && n.Text == "Package":
				cpus = append(cpus, w)
			case strings.HasPrefix(n.SensorId, "/gpu-") && (n.Text == "GPU Package" || n.Text == "GPU Power"):
				kind, _, _ := strings.Cut(n.SensorId[len("/gpu-"):], "/")
				out.gpus = append(out.gpus, lhmGPU{kind, hardware, w})
			}
		}
		for _, c := range n.Children {
			walk(c, hardware)
		}
	}
	walk(root, "")
	// Two processor packages would need to be added up; leave that unknown.
	if len(cpus) == 1 {
		out.cpu = number(cpus[0])
	}
	return out
}

// watts reads a power sensor's value.
func watts(n lhmNode) (float64, bool) {
	if n.Type != "Power" {
		return 0, false
	}
	v := n.RawValue
	if v == "" {
		v = n.Value
	}
	// LHM formats with the Windows locale, so the decimal mark may be a comma.
	v = strings.Replace(strings.TrimSpace(strings.TrimSuffix(v, "W")), ",", ".", 1)
	w, err := strconv.ParseFloat(v, 64)
	return w, err == nil && !math.IsNaN(w) && w > 0 && w <= 2500
}

type lhmClient struct {
	url, user, password string
	retry               time.Time
	client              http.Client
}

// newLHM reads the local web server only. Credentials come from the environment.
func newLHM(url string) *lhmClient {
	return &lhmClient{
		url:      url,
		user:     os.Getenv("WATTSCOPE_LHM_USER"),
		password: os.Getenv("WATTSCOPE_LHM_PASSWORD"),
		client: http.Client{
			Timeout:       500 * time.Millisecond,
			Transport:     &http.Transport{Proxy: nil},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

const lhmURL = "http://127.0.0.1:8085/data.json"

// read backs off after a failure so a missing server does not slow sampling.
func (l *lhmClient) read() lhmReadings {
	if time.Now().Before(l.retry) {
		return lhmReadings{}
	}
	r := l.fetch()
	if r.cpu == nil && len(r.gpus) == 0 {
		l.retry = time.Now().Add(10 * time.Second)
	}
	return r
}

func (l *lhmClient) fetch() lhmReadings {
	req, err := http.NewRequest("GET", l.url, nil)
	if err != nil {
		return lhmReadings{}
	}
	if l.user != "" {
		req.SetBasicAuth(l.user, l.password)
	}
	res, err := l.client.Do(req)
	if err != nil {
		return lhmReadings{}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return lhmReadings{}
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return lhmReadings{}
	}
	return lhmParse(data)
}
