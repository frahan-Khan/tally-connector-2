//go:build !windows

package main

import (
	"errors"
	"os"
)

func isService() bool { return false }
func runService()     {}

func installService() error   { return errors.New("the service is only available on Windows") }
func uninstallService() error { return errors.New("the service is only available on Windows") }

func rawMachineID() string {
	b, err := os.ReadFile("/etc/machine-id")
	if err != nil {
		h, _ := os.Hostname()
		return h
	}
	return string(b)
}
