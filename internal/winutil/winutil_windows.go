//go:build windows

// Package winutil holds the Windows pieces the agent and its setup share: the per-user single-instance lock and stop
// signal, Authenticode verification and console attachment.
package winutil

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Names are per Windows session ("Local\"), so each signed-in user's agent is separate.
const (
	agentMutex = `Local\ExcelTallyConnectorAgent`
	stopEvent  = `Local\ExcelTallyConnectorAgentStop`
)

// Instance is the agent's single-instance lock and the event that asks it to stop.
type Instance struct {
	mutex, stop windows.Handle
}

// ErrRunning: another agent already runs for this user.
var ErrRunning = errors.New("the agent is already running")

// Acquire takes the single-instance lock, and clears any stop request left from before.
func Acquire() (*Instance, error) {
	m, err := windows.CreateMutex(nil, false, windows.StringToUTF16Ptr(agentMutex))
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		windows.CloseHandle(m)
		return nil, ErrRunning
	}
	if err != nil {
		return nil, err
	}
	ev, err := windows.CreateEvent(nil, 1, 0, windows.StringToUTF16Ptr(stopEvent))
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		windows.CloseHandle(m)
		return nil, err
	}
	_ = windows.ResetEvent(ev)
	return &Instance{mutex: m, stop: ev}, nil
}

// WaitStop blocks until something (the setup) asks this agent to stop.
func (i *Instance) WaitStop() { _, _ = windows.WaitForSingleObject(i.stop, windows.INFINITE) }

func (i *Instance) Close() {
	windows.CloseHandle(i.stop)
	windows.CloseHandle(i.mutex)
}

// Running is whether an agent holds the single-instance lock for this user.
func Running() bool {
	m, err := windows.OpenMutex(windows.SYNCHRONIZE, false, windows.StringToUTF16Ptr(agentMutex))
	if err != nil {
		return false
	}
	windows.CloseHandle(m)
	return true
}

// StopAgent asks this user's agent to stop and waits up to timeout for it to exit. If it does not, any process
// running exe (the installed agent) is terminated. True when no agent runs any more.
func StopAgent(exe string, timeout time.Duration) bool {
	if ev, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, windows.StringToUTF16Ptr(stopEvent)); err == nil {
		_ = windows.SetEvent(ev)
		windows.CloseHandle(ev)
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !Running() && len(processesOf(exe)) == 0 {
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	for _, pid := range processesOf(exe) {
		if h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid); err == nil {
			_ = windows.TerminateProcess(h, 1)
			_, _ = windows.WaitForSingleObject(h, 5000)
			windows.CloseHandle(h)
		}
	}
	return len(processesOf(exe)) == 0
}

// processesOf lists the processes whose image is exe (case-insensitive full path).
func processesOf(exe string) []uint32 {
	if exe == "" {
		return nil
	}
	want := strings.ToLower(filepath.Clean(exe))
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var out []uint32
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if !strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), filepath.Base(exe)) || e.ProcessID == uint32(os.Getpid()) {
			continue
		}
		if p := imagePath(e.ProcessID); p != "" && strings.ToLower(filepath.Clean(p)) == want {
			out = append(out, e.ProcessID)
		}
	}
	return out
}

func imagePath(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

// VerifySignature checks path's Authenticode signature with Windows' own trust policy (WinVerifyTrust).
func VerifySignature(path string) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	data := &windows.WinTrustData{
		Size:             uint32(unsafe.Sizeof(windows.WinTrustData{})),
		UIChoice:         windows.WTD_UI_NONE,
		RevocationChecks: windows.WTD_REVOKE_NONE,
		UnionChoice:      windows.WTD_CHOICE_FILE,
		StateAction:      windows.WTD_STATEACTION_VERIFY,
		FileOrCatalogOrBlobOrSgnrOrCert: unsafe.Pointer(&windows.WinTrustFileInfo{
			Size: uint32(unsafe.Sizeof(windows.WinTrustFileInfo{})), FilePath: p,
		}),
	}
	verr := windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, data)
	data.StateAction = windows.WTD_STATEACTION_CLOSE
	_ = windows.WinVerifyTrustEx(windows.InvalidHWND, &windows.WINTRUST_ACTION_GENERIC_VERIFY_V2, data)
	return verr
}

var attachConsole = windows.NewLazySystemDLL("kernel32.dll").NewProc("AttachConsole")

// AttachParentConsole lets a windows-subsystem program print to the console it was started from (if any).
func AttachParentConsole() {
	const attachParentProcess = ^uintptr(0) // (DWORD)-1
	if r, _, _ := attachConsole.Call(attachParentProcess); r == 0 {
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout, os.Stderr = f, f
	}
}

var messageBoxTimeout = windows.NewLazySystemDLL("user32.dll").NewProc("MessageBoxTimeoutW")

// ConfirmBox asks the signed-in user a Yes/No question in a topmost box that closes itself after timeout (No).
// "No" is the default button, so a stray Enter never confirms.
func ConfirmBox(title, text string, timeout time.Duration) bool {
	const yesNo, warning, defButton2, systemModal, setForeground, topmost = 0x4, 0x30, 0x100, 0x1000, 0x10000, 0x40000
	t, _ := windows.UTF16PtrFromString(title)
	m, _ := windows.UTF16PtrFromString(text)
	r, _, _ := messageBoxTimeout.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)),
		yesNo|warning|defButton2|systemModal|setForeground|topmost, 0, uintptr(timeout.Milliseconds()))
	return r == 6 // IDYES
}
