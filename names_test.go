package main

import "testing"

func TestLabels(t *testing.T) {
	proc := map[uint32]process{
		10: {"svchost.exe", 1, 0, 0},
		11: {"svchost.exe", 2, 0, 0},
		20: {"Teams.exe", 3, 0, 0},
		21: {"msedgewebview2.exe", 4, 0, 0},
		22: {"msedgewebview2.exe", 5, 0, 0},
		30: {"msedgewebview2.exe", 6, 0, 0}, // parent ID reused by a younger process
		31: {"later.exe", 9, 0, 0},
		40: {"audiodg.exe", 7, 0, 0},
		50: {"chrome.exe", 8, 0, 0},
	}
	parents := map[uint32]uint32{21: 20, 22: 21, 30: 31, 40: 10}
	descriptions := map[uint32]string{20: "Microsoft Teams", 40: "Windows 오디오 장치 그래프 격리", 50: "chrome", 10: "Host Process"}
	listings := 0
	n := namer{
		describe: func(pid uint32) (string, bool) { return descriptions[pid], true },
		services: func() map[uint32][]service {
			listings++
			return map[uint32][]service{10: {{"wuauserv", "Windows 업데이트"}}, 11: {{"c", "다"}, {"a", "가"}, {"b", "나"}}}
		},
	}
	got := n.labels(proc, parents)
	want := map[uint32]label{
		10: {"서비스 호스트: Windows 업데이트", "wuauserv"},
		11: {"서비스 호스트: 가, 나 외 1개", "a+b+c"},
		20: {"Microsoft Teams", ""},
		21: {"WebView2 · Microsoft Teams", "teams.exe"},
		22: {"WebView2 · Microsoft Teams", "teams.exe"},
		40: {"Windows 오디오 장치 그래프 격리", ""},
	}
	for id := range proc {
		if got[id] != want[id] {
			t.Errorf("process %d: %+v, want %+v", id, got[id], want[id])
		}
	}
	n.labels(proc, parents)
	if listings != 1 {
		t.Error("services listed", listings, "times for the same hosts")
	}
	proc[12] = process{"svchost.exe", 10, 0, 0}
	delete(proc, 50)
	n.labels(proc, parents)
	if listings != 2 {
		t.Error("a new host did not refresh the services")
	}
	if _, kept := n.titles[instance{50, 8}]; kept {
		t.Error("an exited process is still remembered")
	}
}

// A description that could not be read yet is asked again, and only once after.
func TestLabelsRetry(t *testing.T) {
	calls, ready := 0, false
	n := namer{describe: func(uint32) (string, bool) { calls++; return "앱", ready }}
	proc := map[uint32]process{1: {"a.exe", 1, 0, 0}}
	if got := n.labels(proc, nil); got[1] != (label{}) {
		t.Fatal(got)
	}
	ready = true
	n.labels(proc, nil)
	if got := n.labels(proc, nil); got[1].title != "앱" || calls != 2 {
		t.Fatal(got, calls)
	}
}

func TestDosPath(t *testing.T) {
	drives := map[string]string{`\Device\HarddiskVolume1`: "D:", `\Device\HarddiskVolume10`: "E:"}
	for native, want := range map[string]string{
		`\Device\HarddiskVolume1\a\b.exe`:   `D:\a\b.exe`,
		`\Device\HarddiskVolume10\a.exe`:    `E:\a.exe`,
		`\Device\Mup\server\share\tool.exe`: "",
		`\Device\HarddiskVolume1`:           "",
	} {
		if got := dosPath(native, drives); got != want {
			t.Errorf("%s: %q, want %q", native, got, want)
		}
	}
}
