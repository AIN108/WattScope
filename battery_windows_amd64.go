package main

import "unsafe"

var (
	powrprof  = systemDLL("powrprof.dll")
	powerInfo = powrprof.NewProc("CallNtPowerInformation")
)

// readBattery returns nil on a PC without a battery. No elevation is needed.
func readBattery() *batteryPack {
	var state [32]byte
	if status, _, _ := powerInfo.Call(5, 0, 0, uintptr(unsafe.Pointer(&state[0])), uintptr(len(state))); uint32(status) != 0 { // SystemBatteryState
		return nil
	}
	p := parseBattery(state[:])
	if p != nil {
		var status [12]byte // SYSTEM_POWER_STATUS; the third byte is the percentage
		if r, _, _ := powerStatus.Call(uintptr(unsafe.Pointer(&status[0]))); r != 0 && status[2] <= 100 {
			p.percent = int(status[2])
		}
	}
	return p
}
