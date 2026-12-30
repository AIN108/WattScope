package main

import (
	"encoding/binary"
	"testing"
)

const mb, gb = uint64(1 << 20), uint64(1 << 30)

func card(name string, vendor, device uint32, luid uint32, memory uint64) adapter {
	return adapter{name: name, vendor: vendor, device: device, low: luid, dedicated: memory}
}

func TestGroupGPUs(t *testing.T) {
	basic := adapter{vendor: 0x1414, low: 9, software: true}
	// A desktop where Windows lists the graphics card three times.
	g := groupGPUs([]adapter{
		card("Intel(R) UHD Graphics 770", vendorIntel, 0xa780, 1, 128*mb),
		card("NVIDIA GeForce RTX 3080", vendorNVIDIA, 0x2206, 2, 10*gb),
		card("NVIDIA GeForce RTX 3080", vendorNVIDIA, 0x2206, 3, 10*gb),
		card("NVIDIA GeForce RTX 3080", vendorNVIDIA, 0x2206, 4, 10*gb),
		basic,
	})
	if len(g) != 2 || g[0].vendor != vendorNVIDIA || g[0].integrated || len(g[0].luids) != 3 || !g[1].integrated {
		t.Fatalf("desktop: %+v", g)
	}
	if g = groupGPUs([]adapter{card("AMD Radeon RX 7800 XT", vendorAMD, 0x747e, 1, 16*gb), card("AMD Radeon RX 7800 XT", vendorAMD, 0x747e, 2, 16*gb)}); len(g) != 1 || len(g[0].luids) != 2 {
		t.Fatalf("two AMD cards: %+v", g)
	}
	virtual := card("Virtual Display", 0x1234, 1, 5, 0)
	if g = groupGPUs([]adapter{virtual, card("Intel(R) Arc(TM) 140V GPU (16GB)", vendorIntel, 0x64a0, 1, 128*mb), basic}); len(g) != 1 || !g[0].integrated {
		t.Fatalf("laptop: %+v", g)
	}
	if g = groupGPUs([]adapter{virtual}); len(g) != 1 {
		t.Fatalf("only an unknown adapter: %+v", g)
	}
	for _, c := range []struct {
		name       string
		vendor     uint32
		memory     uint64
		integrated bool
	}{
		{"Intel(R) Arc(TM) B580 Graphics", vendorIntel, 12 * gb, false},
		{"Intel(R) Arc(TM) A370M Graphics", vendorIntel, 4 * gb, false},
		{"Intel(R) Arc(TM) Pro B60 Graphics", vendorIntel, 24 * gb, false},
		{"Intel(R) Arc(TM) 140V GPU (8GB)", vendorIntel, 128 * mb, true},
		{"Intel(R) Arc(TM) 140V GPU (16GB)", vendorIntel, 8 * gb, true},
		{"Intel(R) Arc(TM) Graphics", vendorIntel, 8 * gb, true},
		{"Intel(R) Iris(R) Xe Graphics", vendorIntel, 128 * mb, true},
		{"AMD Radeon RX 7800 XT", vendorAMD, 16 * gb, false},
		{"AMD Radeon RX 7600M XT", vendorAMD, 8 * gb, false},
		{"AMD Radeon(TM) Graphics", vendorAMD, 512 * mb, true},
		{"AMD Radeon 780M Graphics", vendorAMD, 4 * gb, true},
		{"AMD Radeon 610M", vendorAMD, 4 * gb, true},
	} {
		if got := integrated(adapter{name: c.name, vendor: c.vendor, dedicated: c.memory}); got != c.integrated {
			t.Error(c.name, "integrated =", got)
		}
	}
}

func TestGPUUsage(t *testing.T) {
	row := func(pid uint32, luid string, rate float64) engineRate {
		_, id, ok := engineID("pid_1_luid_0x00000000_" + luid + "_phys_0_eng_0_engtype_3D")
		if !ok {
			t.Fatal(luid)
		}
		return engineRate{pid, id, rate, true}
	}
	gpus := groupGPUs([]adapter{card("a", vendorNVIDIA, 1, 0xabcd, 8*gb), card("b", vendorIntel, 2, 7, 128*mb)})
	rows := []engineRate{row(1, "0x00000007", 10), row(2, "0x0000ABCD", 40), row(2, "0x0000ABCD", 5), row(3, "0x00000099", 80)} // 99: an NPU
	_, util := gpuUsage(rows, gpus)
	if len(util[0]) != 1 || util[0][2] != 45 || len(util[1]) != 1 || util[1][1] != 10 {
		t.Fatal(util)
	}
	found, util := gpuUsage(rows[:2], nil) // no adapter list: one group per LUID
	if len(found) != 2 || len(util) != 2 {
		t.Fatal(found, util)
	}
}

func TestMeterPowers(t *testing.T) {
	pkg, igpu := meterPowers(map[string]float64{"RAPL_Package0_PKG": 12000, "RAPL_Package0_PP0": 7000, "RAPL_Package0_PP1": 2500, "RAPL_Package0_DRAM": 900})
	check(t, pkg, 12)
	check(t, igpu, 2.5)
	// AMD lists every core next to the package.
	pkg, igpu = meterPowers(map[string]float64{"RAPL_Package0_PKG": 66610, "RAPL_Package0_Core0_CORE": 5000, "RAPL_Package0_Core1_CORE": 4000})
	check(t, pkg, 66.61)
	if igpu != nil {
		t.Fatal("invented graphics reading")
	}
	pkg, _ = meterPowers(map[string]float64{"RAPL_Package0_PKG": 50000, "RAPL_Package1_PKG": 70000})
	check(t, pkg, 120)
	pkg, _ = meterPowers(map[string]float64{"Apu Power": 15000})
	check(t, pkg, 15)
	for _, bad := range []map[string]float64{nil, {"RAPL_Package0_PKG": 0}, {"RAPL_Package0_PKG": 9e9}, {"Battery": 4000}} {
		if pkg, _ := meterPowers(bad); pkg != nil {
			t.Fatal("accepted", bad)
		}
	}
}

// hybrid is a laptop with an integrated and a discrete GPU.
func hybrid(i int) sample {
	f := fixture(i)
	f.gpus = []gpuReading{
		{key: "d", name: "discrete", power: number(60), util: map[uint32]float64{3: 80}},
		{key: "i", name: "integrated", power: number(5), util: map[uint32]float64{1: 30}, integrated: true},
	}
	f.cpuPower = number(40)
	return f
}

func TestIntegratedAndDiscreteGPU(t *testing.T) {
	m := meter{cfg: Config{CPUIdle: number(5), GPUIdle: number(10)}}
	m.auto = map[string]*baseline{"gpu i": {w: number(1)}}
	m.update(hybrid(1))
	s := m.update(hybrid(2))
	check(t, s.CPUW, 35)     // the integrated GPU's 5 W is not counted twice
	check(t, s.CPUExtra, 30) // 35 - 5
	check(t, s.GPUExtra, 54) // discrete 60-10, integrated 5-1
	check(t, s.GPUW, 60)     // the discrete GPU takes the manual setting
	rows := map[string]Row{}
	for _, r := range s.Rows {
		rows[r.Name] = r
	}
	check(t, rows["game.exe"].GPUW, 50)
	for name, r := range rows {
		if name != "game.exe" {
			check(t, r.GPUW, 4) // the browser, on the integrated GPU
		}
	}
	if len(s.GPUs) != 2 || !s.GPUs[1].Integrated {
		t.Fatal(s.GPUs)
	}
}

func TestIntegratedGPUWithoutReading(t *testing.T) {
	m := meter{cfg: Config{CPUIdle: number(10)}}
	at := func(i int) sample {
		f := hybrid(i)
		f.gpus = f.gpus[1:]
		f.gpus[0].power = nil
		return f
	}
	m.update(at(1))
	s := m.update(at(2))
	check(t, s.CPUW, 40) // its power stays in the package
	if s.GPUExtra != nil || s.Rows[0].GPUW != nil || s.GPU == nil {
		t.Fatal("GPU power without a reading")
	}
}

func TestBatteryHasItsOwnBaseline(t *testing.T) {
	m := meter{}
	i := 1
	feed := func(cpu float64, battery bool) (s Snapshot) {
		for n := 0; n <= quietWarmup; n++ {
			f := quietSample(i, cpu)
			f.battery = battery
			s = m.update(f)
			i++
		}
		return
	}
	check(t, feed(8, true).CPUBase, 8)
	check(t, feed(20, false).CPUBase, 20)
	check(t, feed(9, true).CPUBase, 8)
}

func TestLHMGPU(t *testing.T) {
	node := func(name, id, sensor, w string) string {
		return `{"Text":"` + name + `","HardwareId":"` + id + `","Children":[{"Text":"Powers","Children":[{"Text":"` + sensor + `","Type":"Power","SensorId":"` + id + `/power/0","RawValue":"` + w + ` W"}]}]}`
	}
	r := lhmParse([]byte(`{"Children":[` +
		node("AMD Radeon RX 7800 XT", "/gpu-amd/0", "GPU Package", "120.5") + "," +
		node("AMD Radeon(TM) Graphics", "/gpu-amd/1", "GPU Package", "14.0") + "," +
		node("Intel UHD", "/gpu-intel-integrated/0", "GPU Power", "3.0") + "]}"))
	check(t, r.gpu("amd", "amd radeon rx 7800 xt"), 120.5)
	check(t, r.gpu("intel-integrated", "anything"), 3)
	if r.gpu("amd", "another card") != nil || r.gpu("nvidia", "") != nil {
		t.Fatal("ambiguous or missing reading used")
	}
}

func TestAMDDriverData(t *testing.T) {
	record := func(index, bus uint32, udid string) []byte {
		b := make([]byte, adlAdapterSize)
		binary.LittleEndian.PutUint32(b[4:], index)
		copy(b[8:], udid)
		binary.LittleEndian.PutUint32(b[264:], bus)
		return b
	}
	var b []byte
	b = append(b, record(0, 3, "PCI_VEN_1002&DEV_747E&SUBSYS_1234&REV_C8_4&2")...)
	b = append(b, record(1, 3, "PCI_VEN_1002&DEV_747E&SUBSYS_1234&REV_C8_4&2")...) // second output
	b = append(b, record(2, 9, "PCI_VEN_10DE&DEV_2206")...)
	gpus := adlGPUs(b)
	if len(gpus) != 1 || gpus[0].device != 0x747e || len(gpus[0].indices) != 2 || gpus[0].indices[1] != 1 {
		t.Fatalf("%+v", gpus)
	}
	if len(matchAMD(gpus, 0x747e, false)) != 1 || len(matchAMD(gpus, 0x1111, true)) != 1 {
		t.Fatal("not matched")
	}
	if len(matchAMD(gpus, 0x1111, false)) != 0 {
		t.Fatal("guessed among several")
	}

	log := make([]byte, adlPMLogDataSize)
	set := func(sensor, w int) {
		binary.LittleEndian.PutUint32(log[4+8*sensor:], 1)
		binary.LittleEndian.PutUint32(log[8+8*sensor:], uint32(w))
	}
	if adlPower(log) != nil || adlPower(log[:10]) != nil {
		t.Fatal("power from nothing")
	}
	set(adlASICPower, 150)
	check(t, adlPower(log), 150)
	set(adlBoardPower, 190)
	check(t, adlPower(log), 190)
}
