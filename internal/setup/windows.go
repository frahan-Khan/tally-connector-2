//go:build windows

package setup

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"tallyconnector2/internal/config"
	"tallyconnector2/internal/discovery"
	"tallyconnector2/internal/winutil"
)

// CurrentUser is HKEY_CURRENT_USER: everything the setup registers is for this Windows user only.
type CurrentUser struct{}

func (CurrentUser) GetString(key, name string) (string, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.QUERY_VALUE)
	if err != nil {
		return "", err
	}
	defer k.Close()
	v, _, err := k.GetStringValue(name)
	return v, err
}

func (CurrentUser) SetString(key, name, value string) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, key, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetStringValue(name, value)
}

func (CurrentUser) SetDWord(key, name string, value uint32) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, key, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetDWordValue(name, value)
}

func (CurrentUser) DeleteValue(key, name string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.SET_VALUE)
	if err != nil {
		return nil
	}
	defer k.Close()
	if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

func (CurrentUser) DeleteKey(key string) error {
	if err := registry.DeleteKey(registry.CURRENT_USER, key); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

// WindowsHooks stop and start the real agent.
func WindowsHooks() Hooks {
	return Hooks{
		StopAgent:  func(exe string) bool { return winutil.StopAgent(exe, 15*time.Second) },
		StartAgent: StartAgent,
	}
}

// StartAgent starts the installed agent hidden, as sign-in does, and waits until it holds its single-instance lock.
func StartAgent(exe string) error {
	cmd := exec.Command(exe, "background")
	cmd.Dir = filepath.Dir(exe)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP, HideWindow: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	deadline := time.After(10 * time.Second)
	for {
		if winutil.Running() {
			return nil
		}
		select {
		case err := <-done: // it exited at once: blocked (antivirus, policy) or crashed
			if err == nil {
				err = errors.New("it stopped immediately")
			}
			return err
		case <-deadline:
			return errors.New("it did not start within 10 seconds")
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// OwnServices are the Windows services this project itself may have registered with a command-line install
// (tally-agent install-service): the current name and the name versions up to 1.3.x used. A per-user install must not
// run beside one of them (two agents for one PC), so the setup offers to remove them. Only these exact names are ever
// opened: another project's services (for example inven-logic's TallySync) are never touched.
var OwnServices = []string{config.ServiceName, "TallyConnector2Agent"}

// LegacyServiceInstalled says whether one of OwnServices exists (read-only check: needs no administrator rights).
func LegacyServiceInstalled() bool {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return false
	}
	defer windows.CloseServiceHandle(m)
	for _, name := range OwnServices {
		if s, err := windows.OpenService(m, windows.StringToUTF16Ptr(name), windows.SERVICE_QUERY_STATUS); err == nil {
			windows.CloseServiceHandle(s)
			return true
		}
	}
	return false
}

// RemoveLegacyService stops and deletes OwnServices and their machine-wide data folders
// (%ProgramData%\<service name>). It must run elevated (the setup asks Windows for permission first, with the user's
// consent).
func RemoveLegacyService() error {
	m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return err
	}
	defer windows.CloseServiceHandle(m)
	var errs []error
	for _, name := range OwnServices {
		if err := removeService(m, name); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

func removeService(m windows.Handle, name string) error {
	s, err := windows.OpenService(m, windows.StringToUTF16Ptr(name), windows.SERVICE_STOP|windows.SERVICE_QUERY_STATUS|windows.DELETE)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return nil
		}
		return err
	}
	defer windows.CloseServiceHandle(s)
	var st windows.SERVICE_STATUS
	_ = windows.ControlService(s, windows.SERVICE_CONTROL_STOP, &st)
	for i := 0; i < 50; i++ {
		if windows.QueryServiceStatus(s, &st) != nil || st.CurrentState == windows.SERVICE_STOPPED {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err := windows.DeleteService(s); err != nil && !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
		return err
	}
	if pd := os.Getenv("ProgramData"); pd != "" {
		_ = os.RemoveAll(filepath.Join(pd, name)) // its credential: that device must be paired again
	}
	return nil
}

// TallyPrimeOpen says whether a tally.exe is running on this PC (for the wizard's advice when no company is found).
func TallyPrimeOpen() bool {
	eps, err := discovery.Discover(nil, true)
	if err != nil {
		return false
	}
	for _, e := range eps {
		if len(e.Tally) > 0 {
			return true
		}
	}
	return tallyProcess()
}

func tallyProcess() bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(snap)
	e := windows.ProcessEntry32{}
	e.Size = uint32(sizeofProcessEntry)
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if n := windows.UTF16ToString(e.ExeFile[:]); n == "tally.exe" || n == "Tally.exe" || n == "TALLY.EXE" {
			return true
		}
	}
	return false
}

var sizeofProcessEntry = unsafe.Sizeof(windows.ProcessEntry32{})
