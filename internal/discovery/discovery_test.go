package discovery

import (
	"net"
	"testing"
)

// Discovery only reads the process and TCP tables; it sends nothing to any program.
func TestDiscoverSeesOurOwnListener(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	eps, err := Discover([]int{port}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(eps) != 1 || eps[0].Port != port {
		t.Fatalf("endpoints: %+v", eps)
	}
	if Supported && (len(eps[0].Listeners) != 1 || eps[0].Ambiguous()) {
		t.Fatalf("expected exactly this test process listening: %+v", eps[0])
	}
}
