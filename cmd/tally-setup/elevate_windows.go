//go:build windows

package main

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

var pShellExecuteEx = windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")

type shellExecuteInfo struct {
	Size                    uint32
	Mask                    uint32
	Hwnd                    uintptr
	Verb, File, Params, Dir *uint16
	Show                    int32
	InstApp, IDList         uintptr
	Class                   *uint16
	KeyClass                uintptr
	HotKey                  uint32
	IconOrMonitor           uintptr
	Process                 windows.Handle
}

// runElevated runs exe with args as administrator - Windows shows its permission prompt (UAC), nothing bypasses it -
// and waits for it to finish.
func runElevated(exe, args string) error {
	info := shellExecuteInfo{Mask: 0x40 /* SEE_MASK_NOCLOSEPROCESS */, Verb: utf16("runas"), File: utf16(exe), Params: utf16(args), Show: 0}
	info.Size = uint32(unsafe.Sizeof(info))
	if r, _, err := pShellExecuteEx.Call(uintptr(unsafe.Pointer(&info))); r == 0 {
		return err // includes ERROR_CANCELLED when the user says no
	}
	if info.Process == 0 {
		return errors.New("no process")
	}
	defer windows.CloseHandle(info.Process)
	_, _ = windows.WaitForSingleObject(info.Process, 120000)
	var code uint32
	if windows.GetExitCodeProcess(info.Process, &code) == nil && code != 0 {
		return errors.New("the removal failed")
	}
	return nil
}
