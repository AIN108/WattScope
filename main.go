package main

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

//go:embed dashboard.html
var page []byte

const version = "0.3.0"

type app struct {
	sync.Mutex
	host, key, path string
	done            chan struct{}
	demo            bool
	m               meter
	state           Snapshot
}

func (a *app) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Host != a.host {
		http.Error(w, "host", 403)
		return
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	if r.URL.Path == "/" && r.Method == "GET" {
		h.Set("Content-Type", "text/html; charset=utf-8")
		w.Write(page)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+a.key || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+a.host) {
		http.Error(w, "denied", 403)
		return
	}
	if r.URL.Path == "/status" && r.Method == "GET" {
		a.Lock()
		v := a.state
		a.Unlock()
		h.Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(struct {
			Snapshot
			Demo    bool
			Version string
		}{v, a.demo, version})
		return
	}
	if r.Method != "POST" {
		http.Error(w, "method", 405)
		return
	}
	var c Config
	if r.URL.Path == "/settings" {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		dec.DisallowUnknownFields()
		var input *Config
		if dec.Decode(&input) != nil || input == nil || !input.valid() || dec.Decode(&struct{}{}) != io.EOF {
			http.Error(w, "invalid settings", 400)
			return
		}
		c = *input
		if !a.demo {
			data, _ := json.Marshal(c)
			if a.path == "" || os.MkdirAll(filepath.Dir(a.path), 0700) != nil || os.WriteFile(a.path, data, 0600) != nil {
				http.Error(w, "cannot save", 500)
				return
			}
		}
	}
	a.Lock()
	defer a.Unlock()
	switch r.URL.Path {
	case "/settings", "/reset":
		if r.URL.Path == "/reset" {
			c = a.m.cfg
		}
		a.m = meter{cfg: c, auto: a.m.auto}
		a.state = Snapshot{Config: c, Paused: a.state.Paused}
	case "/interval/start":
		a.m.startInterval(time.Now())
		a.state.Interval = a.m.report()
	case "/interval/stop":
		a.m.stopInterval(time.Now())
		a.state.Interval = a.m.report()
	case "/pause":
		a.state.Paused = true
	case "/resume":
		a.state.Paused = false
		a.m.prev = sample{}
	case "/quit":
		select {
		case a.done <- struct{}{}:
		default:
		}
	default:
		http.NotFound(w, r)
		return
	}
	w.WriteHeader(204)
}
func (a *app) monitor(stop chan struct{}) {
	var c *collector
	if !a.demo {
		c = newCollector()
		defer c.close()
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var i uint64
	for {
		var s sample
		if a.demo {
			i++
			s = example(i)
		} else {
			s = c.read()
		}
		a.Lock()
		if !a.state.Paused {
			a.state = a.m.update(s)
		}
		a.Unlock()
		select {
		case <-stop:
			return
		case <-tick.C:
		}
	}
}
func example(i uint64) sample {
	t := float64(i)
	load := 45 + 24*math.Sin(t/5) + 7*math.Sin(t*2)
	return sample{t: time.Now(), total: i * 10000, idle: i * 6900, proc: map[uint32]process{
		1: {"editor.exe", 1, i * 600, i * 600}, 2: {"browser.exe", 2, i * 300, i * 300}, 3: {"render.exe", 3, i * 1800, i * 1800}, 4: {"System", 4, i * 250, i * 250}, 5: {"browser.exe", 5, i * 150, i * 150},
		6: {"svchost.exe", 6, i * 40, i * 40}, 7: {"svchost.exe", 7, i * 20, i * 20}},
		gpus:     []gpuReading{{key: "demo", name: "가상 그래픽 카드", source: "예시", power: number(18 + load*3), util: map[uint32]float64{3: load, 2: 3, 4: 0.5}}},
		cpuPower: number(52 + 6*math.Sin(t/3)), cpuSource: "예시",
		labels: map[uint32]label{1: {title: "예시 코드 편집기"}, 2: {title: "예시 웹 브라우저"}, 5: {title: "예시 웹 브라우저"},
			6: {"서비스 호스트: 예시 업데이트", "update"}, 7: {"서비스 호스트: 예시 네트워크 외 2개", "network"}},
		pack: &batteryPack{discharging: true, watts: number(120 + load*3), remaining: 60 - t/60, percent: 72}}
}
func main() {
	demo := flag.Bool("demo", false, "synthetic preview (no hardware access)")
	noSensors := flag.Bool("no-sensors", false, "do not start LibreHardwareMonitor or HWiNFO64")
	flag.Parse()
	if !*demo && (runtime.GOOS != "windows" || runtime.GOARCH != "amd64") {
		fmt.Println("Requires Windows x64. Preview: --demo")
		return
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		fmt.Println(err)
		return
	}
	defer listener.Close()
	token := make([]byte, 24)
	if _, err = rand.Read(token); err != nil {
		fmt.Println(err)
		return
	}
	a := &app{host: listener.Addr().String(), key: hex.EncodeToString(token), demo: *demo, done: make(chan struct{}, 1)}
	if *demo {
		a.m.cfg = Config{CPUIdle: number(20), GPUIdle: number(15)}
	} else if dir, e := os.UserConfigDir(); e == nil {
		a.path = filepath.Join(dir, "WattScope", "settings.json")
		var cfg Config
		if b, e := os.ReadFile(a.path); e == nil && json.Unmarshal(b, &cfg) == nil && cfg.valid() {
			a.m.cfg = cfg
		}
	}
	a.state.Config = a.m.cfg
	// Install or start a sensor program only for what Windows cannot report.
	if !*demo && !*noSensors {
		if !needsSensorProgram() {
			fmt.Println("Windows 내장 전력 계측을 사용합니다. 추가 설치는 없습니다.")
		} else if newLHM(lhmURL).fetch().cpu == nil {
			fmt.Println(startSensors())
		}
	}
	stop := make(chan struct{})
	defer close(stop)
	go a.monitor(stop)
	server := http.Server{Handler: a, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 20 * time.Second, MaxHeaderBytes: 16384}
	go func() {
		if e := server.Serve(listener); e != nil && e != http.ErrServerClosed {
			fmt.Println(e)
			select {
			case a.done <- struct{}{}:
			default:
			}
		}
	}()
	url := "http://" + a.host + "/#" + a.key
	fmt.Println("WattScope " + version + "   |   Local only   |   Ctrl+C to quit")
	fmt.Println("Keep this window open. Private dashboard URL:")
	fmt.Println(url)
	if runtime.GOOS == "windows" {
		if launch(url) != nil {
			fmt.Println("Open the URL above in a browser.")
		}
	}
	<-a.done
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	server.Shutdown(ctx)
}
