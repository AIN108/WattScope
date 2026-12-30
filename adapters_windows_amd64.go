package main

import (
	"syscall"
	"unsafe"
)

type comObject struct{ vtbl *[16]uintptr }

func (o *comObject) call(method int, args ...uintptr) uint32 {
	r, _, _ := syscall.SyscallN(o.vtbl[method], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return uint32(r)
}
func (o *comObject) release() { o.call(2) }

// DXGI_ADAPTER_DESC1 (x64).
type adapterDesc struct {
	description                         [128]uint16
	vendor, device, subsystem, revision uint32
	video, system, shared               uintptr
	low                                 uint32
	high                                int32
	flags                               uint32
}

// adapters lists DXGI adapters; nil on failure.
func adapters() []adapter {
	create := systemDLL("dxgi.dll").NewProc("CreateDXGIFactory1")
	if create.Find() != nil {
		return nil
	}
	// IID_IDXGIFactory1 {770aae78-f26f-4dba-a829-253c83d1b387}
	iid := syscall.GUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba, Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}}
	var factory *comObject
	if r, _, _ := create.Call(uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&factory))); int32(r) < 0 || factory == nil {
		return nil
	}
	defer factory.release()
	var out []adapter
	for i := 0; i < 64; i++ {
		var a *comObject
		if int32(factory.call(12, uintptr(i), uintptr(unsafe.Pointer(&a)))) < 0 || a == nil { // EnumAdapters1
			break
		}
		var d adapterDesc
		if int32(a.call(10, uintptr(unsafe.Pointer(&d)))) >= 0 { // GetDesc1
			software := d.flags&2 != 0 || d.vendor == 0x1414 && d.device == 0x8c
			out = append(out, adapter{syscall.UTF16ToString(d.description[:]), d.vendor, d.device, d.subsystem, d.revision, d.low, d.high, uint64(d.video), software})
		}
		a.release()
	}
	return out
}
