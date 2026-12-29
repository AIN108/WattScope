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
	Text, Type, SensorId, Value, RawValue string
	Children                              []lhmNode
}

// lhmCPUPower returns the CPU package power, or nil when absent or ambiguous
// (for example two processor packages).
func lhmCPUPower(data []byte) *float64 {
	var root lhmNode
	if json.Unmarshal(data, &root) != nil {
		return nil
	}
	var found []float64
	var walk func(lhmNode)
	walk = func(n lhmNode) {
		intel := strings.HasPrefix(n.SensorId, "/intelcpu/") && n.Text == "CPU Package"
		amd := strings.HasPrefix(n.SensorId, "/amdcpu/") && n.Text == "Package"
		if n.Type == "Power" && (intel || amd) {
			v := n.RawValue
			if v == "" {
				v = n.Value
			}
			// LHM formats with the Windows locale, so the decimal mark may be a comma.
			v = strings.Replace(strings.TrimSpace(strings.TrimSuffix(v, "W")), ",", ".", 1)
			if w, err := strconv.ParseFloat(v, 64); err == nil && !math.IsNaN(w) && w > 0 && w <= 2500 {
				found = append(found, w)
			}
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(root)
	if len(found) != 1 {
		return nil
	}
	return number(found[0])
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

// cpuPower backs off after a failure so a missing server does not slow sampling.
func (l *lhmClient) cpuPower() *float64 {
	if time.Now().Before(l.retry) {
		return nil
	}
	if w := l.fetch(); w != nil {
		return w
	}
	l.retry = time.Now().Add(10 * time.Second)
	return nil
}

func (l *lhmClient) fetch() *float64 {
	req, err := http.NewRequest("GET", l.url, nil)
	if err != nil {
		return nil
	}
	if l.user != "" {
		req.SetBasicAuth(l.user, l.password)
	}
	res, err := l.client.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return nil
	}
	return lhmCPUPower(data)
}
