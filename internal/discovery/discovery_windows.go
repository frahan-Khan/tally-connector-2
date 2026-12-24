//go:build windows

package discovery

import (
	"encoding/binary"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const Supported = true

// Asked of Windows itself (Toolhelp snapshot and GetExtendedTcpTable), not tasklist/netstat, so it also works under
// the restricted LocalService account the agent service runs as.

type proc struct {
	exe string
}

func processes() (map[int]proc, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	out := map[int]proc{}
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		out[int(e.ProcessID)] = proc{exe: windows.UTF16ToString(e.ExeFile[:])}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, err
	}
	return out, nil
}

var getExtendedTCPTable = windows.NewLazySystemDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")

const (
	afInet, afInet6          = 2, 23
	tcpTableOwnerPIDListener = 3
)

// listeners maps each listening TCP port (IPv4 and IPv6) to the processes listening on it.
func listeners() (map[int]map[int]bool, error) {
	out := map[int]map[int]bool{}
	for _, af := range []uintptr{afInet, afInet6} {
		buf, err := tcpTable(af)
		if err != nil {
			if af == afInet6 {
				continue
			}
			return nil, err
		}
		rowSize, portOff, pidOff := 24, 8, 20 // MIB_TCPROW_OWNER_PID
		if af == afInet6 {
			rowSize, portOff, pidOff = 56, 20, 52 // MIB_TCP6ROW_OWNER_PID
		}
		if len(buf) < 4 {
			continue
		}
		n := int(binary.LittleEndian.Uint32(buf))
		for i := 0; i < n; i++ {
			row := buf[4+i*rowSize:]
			if len(row) < rowSize {
				break
			}
			port := int(binary.BigEndian.Uint16(row[portOff : portOff+2]))
			pid := int(binary.LittleEndian.Uint32(row[pidOff : pidOff+4]))
			if out[port] == nil {
				out[port] = map[int]bool{}
			}
			out[port][pid] = true
		}
	}
	return out, nil
}

func tcpTable(af uintptr) ([]byte, error) {
	var size uint32
	var buf []byte
	for range 4 {
		var p uintptr
		if len(buf) > 0 {
			p = uintptr(unsafe.Pointer(&buf[0]))
		}
		r, _, _ := getExtendedTCPTable.Call(p, uintptr(unsafe.Pointer(&size)), 0, af, tcpTableOwnerPIDListener, 0)
		switch windows.Errno(r) {
		case windows.ERROR_INSUFFICIENT_BUFFER:
			buf = make([]byte, size)
		case 0:
			return buf, nil
		default:
			return nil, windows.Errno(r)
		}
	}
	return nil, errors.New("the TCP table kept growing while it was read")
}

func describe(pid int, procs map[int]proc) Process {
	p := Process{PID: pid, Executable: procs[pid].exe}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return p
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_PATH)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) == nil {
		p.Executable = windows.UTF16ToString(buf[:n])
	}
	var c, x, k, u windows.Filetime
	if windows.GetProcessTimes(h, &c, &x, &k, &u) == nil {
		p.StartedAt = time.Unix(0, c.Nanoseconds()).UTC().Format(time.RFC3339)
	}
	return p
}

func isTally(exe string) bool { return strings.EqualFold(filepath.Base(exe), "tally.exe") }

// Discover returns every port a tally.exe listens on, plus the given extra ports, with all their listeners.
func Discover(extra []int, includeTally bool) ([]Endpoint, error) {
	procs, err := processes()
	if err != nil {
		return nil, err
	}
	lst, err := listeners()
	if err != nil {
		return nil, err
	}
	want := map[int]bool{}
	for _, p := range extra {
		want[p] = true
	}
	if includeTally {
		for port, pids := range lst {
			for pid := range pids {
				if isTally(procs[pid].exe) {
					want[port] = true
				}
			}
		}
	}
	var out []Endpoint
	for port := range want {
		e := Endpoint{Port: port}
		for pid := range lst[port] {
			d := describe(pid, procs)
			e.Listeners = append(e.Listeners, d)
			if isTally(procs[pid].exe) {
				e.Tally = append(e.Tally, d)
			}
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out, nil
}
