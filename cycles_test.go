package main

import "testing"

func TestCycleSplit(t *testing.T) {
	m := newTestMeter()
	at := func(i uint64) sample {
		f := fixture(int(i))
		// short.exe runs between clock ticks: no ticks, but a quarter of the cycles.
		f.proc = map[uint32]process{
			1: {"short.exe", 1, 0, 100 * i},
			3: {"game.exe", 3, 200 * i, 300 * i}}
		f.gpu, f.gpuPower = map[uint32]float64{}, nil
		return f
	}
	m.update(at(1))
	s := m.update(at(2))
	byName := map[string]Row{}
	for _, r := range s.Rows {
		byName[r.Name] = r
	}
	// 20% of capacity was charged to processes, 50% was busy.
	check(t, number(byName["short.exe"].CPU), 5)
	check(t, number(byName["game.exe"].CPU), 15)
	check(t, byName["short.exe"].CPUW, 50*5./50)
	check(t, byName["game.exe"].CPUW, 50*15./50)
	check(t, s.Unassigned, 30) // unchanged by the split
}
