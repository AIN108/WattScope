package main

import (
	"testing"
	"time"
	"unsafe"
)

func TestWindowsSampler(t *testing.T) {
	c := newCollector()
	defer c.close()
	m := meter{cfg: Config{CPUModel: 65}}
	m.update(c.read())
	time.Sleep(time.Second)
	s := m.update(c.read())
	if !s.Ready || s.CPU == nil || len(s.Rows) < 1 || s.W == nil {
		t.Fatalf("sampler unavailable: %s", s.Note)
	}
	t.Logf("CPU snapshot OK; GPU counters %t; CPU power %t; GPU power %t", s.Engines, s.CPUW != nil, s.GPUW != nil)
}

func TestAdapters(t *testing.T) {
	if n := unsafe.Sizeof(adapterDesc{}); n != 312 {
		t.Fatal("DXGI_ADAPTER_DESC1 size", n)
	}
	all := adapters()
	if len(all) == 0 {
		t.Fatal("DXGI enumeration failed")
	}
	t.Logf("adapters %+v, targets %q", all, targetAdapters(all, false))
}
