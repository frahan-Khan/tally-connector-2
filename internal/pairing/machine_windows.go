//go:build windows

package pairing

import (
	"os"

	"golang.org/x/sys/windows/registry"
)

func rawMachineID() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Cryptography`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		h, _ := os.Hostname()
		return h
	}
	defer k.Close()
	v, _, err := k.GetStringValue("MachineGuid")
	if err != nil {
		h, _ := os.Hostname()
		return h
	}
	return v
}
