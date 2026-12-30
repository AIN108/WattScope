package main

import (
	"syscall"
	"unsafe"
)

var localAlloc = kernel.NewProc("LocalAlloc")

// amdDriver reads AMD GPU power from the graphics driver's library, as NVML is
// used for NVIDIA. Nothing has to be installed or elevated.
type amdDriver struct {
	context               uintptr
	destroy, query, older *syscall.LazyProc
	gpus                  []adlGPU
}

// newAMDDriver returns nil when the PC has no AMD graphics driver.
func newAMDDriver() *amdDriver {
	lib := systemDLL("atiadlxx.dll")
	create := lib.NewProc("ADL2_Main_Control_Create")
	destroy := lib.NewProc("ADL2_Main_Control_Destroy")
	count := lib.NewProc("ADL2_Adapter_NumberOfAdapters_Get")
	info := lib.NewProc("ADL2_Adapter_AdapterInfo_Get")
	for _, p := range []*syscall.LazyProc{create, destroy, count, info} {
		if p.Find() != nil {
			return nil
		}
	}
	// ADL allocates through this callback: void *(int size).
	alloc := syscall.NewCallback(func(size uintptr) uintptr {
		r, _, _ := localAlloc.Call(0x40, uintptr(uint32(size))) // zeroed memory
		return r
	})
	a := &amdDriver{destroy: destroy}
	if r, _, _ := create.Call(alloc, 1, uintptr(unsafe.Pointer(&a.context))); int32(r) != 0 {
		return nil
	}
	var n int32
	if r, _, _ := count.Call(a.context, uintptr(unsafe.Pointer(&n))); int32(r) != 0 || n <= 0 || n > 256 {
		a.close()
		return nil
	}
	b := make([]byte, int(n)*adlAdapterSize)
	if r, _, _ := info.Call(a.context, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b))); int32(r) != 0 {
		a.close()
		return nil
	}
	a.gpus = adlGPUs(b)
	// Newer cards report through the sensor log, older ones through Overdrive 6.
	if p := lib.NewProc("ADL2_New_QueryPMLogData_Get"); p.Find() == nil {
		a.query = p
	}
	if p := lib.NewProc("ADL2_Overdrive6_CurrentPower_Get"); p.Find() == nil {
		a.older = p
	}
	return a
}

// power reads one physical GPU through whichever of its indices answers.
func (a *amdDriver) power(g adlGPU) *float64 {
	for _, index := range g.indices {
		if w := a.read(index); w != nil {
			return w
		}
	}
	return nil
}

func (a *amdDriver) read(index int32) *float64 {
	if a.query != nil {
		b := make([]byte, adlPMLogDataSize)
		le.PutUint32(b, adlPMLogDataSize)
		if r, _, _ := a.query.Call(a.context, uintptr(index), uintptr(unsafe.Pointer(&b[0]))); int32(r) == 0 {
			if w := adlPower(b); w != nil {
				return w
			}
		}
	}
	if a.older != nil {
		var scaled int32 // watts times 256; type 0 is total power
		if r, _, _ := a.older.Call(a.context, uintptr(index), 0, uintptr(unsafe.Pointer(&scaled))); int32(r) == 0 && scaled > 0 && scaled <= 2500<<8 {
			return number(float64(scaled) / 256)
		}
	}
	return nil
}

// total adds up several GPUs, nil if there is none or one is unreadable.
func (a *amdDriver) total(gpus []adlGPU) (sum *float64) {
	for _, g := range gpus {
		w := a.power(g)
		if w == nil {
			return nil
		}
		sum = plus(sum, w)
	}
	return
}

func (a *amdDriver) close() {
	a.destroy.Call(a.context)
}
