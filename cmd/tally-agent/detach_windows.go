//go:build windows

package main

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"

	"tallyconnector2/internal/winutil"
)

// startDetached starts a program that outlives this one (the setup that replaces this agent).
func startDetached(path string, args ...string) error {
	cmd := exec.Command(path, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP, HideWindow: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func init() { attachConsole = winutil.AttachParentConsole }
