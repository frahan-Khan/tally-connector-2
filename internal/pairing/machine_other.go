//go:build !windows

package pairing

import "os"

func rawMachineID() string {
	b, err := os.ReadFile("/etc/machine-id")
	if err != nil {
		h, _ := os.Hostname()
		return h
	}
	return string(b)
}
