package link

import (
	"context"
	"testing"
)

func TestNewerVersion(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"1.2.0", "1.1.0", true}, {"1.10.0", "1.9.9", true}, {"1.1.0", "1.1.0", false}, {"1.0.9", "1.1.0", false}, {"2.0.0", "dev", true}, {"bad", "1.0.0", false}} {
		if got := NewerVersion(c.a, c.b); got != c.want {
			t.Errorf("NewerVersion(%s,%s)=%v", c.a, c.b, got)
		}
	}
}

func TestUpdateOfferValidation(t *testing.T) {
	ok := UpdateOffer{Version: "1.2.0", SHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", Path: "/agent-api/setup/download"}
	if !ok.Valid() {
		t.Fatal("valid offer refused")
	}
	for _, bad := range []UpdateOffer{
		{Version: "1.2.0", SHA256: ok.SHA256, Path: "https://evil.example/setup.exe"},
		{Version: "1.2.0", SHA256: ok.SHA256, Path: "//evil.example/agent-api/x"},
		{Version: "1.2.0", SHA256: ok.SHA256, Path: "/agent-api/../../x"},
		{Version: "1.2", SHA256: ok.SHA256, Path: ok.Path},
		{Version: "1.2.0", SHA256: "XYZ", Path: ok.Path},
	} {
		if bad.Valid() {
			t.Errorf("accepted %+v", bad)
		}
	}
}

// The agent installs an update only when it is offered a newer, valid version, it can update itself, and no request is in flight.
func TestUpdateIsGated(t *testing.T) {
	srv, url := startServer(t)
	a := newAgent(t, url)
	a.Version = "1.1.0"
	installed := make(chan UpdateOffer, 1)
	a.OnUpdate = func(_ context.Context, o UpdateOffer, report func(string, string)) {
		report("installing", "")
		installed <- o
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.Run(ctx)
	c := <-srv.conns
	send(t, c, map[string]any{"type": "welcome", "status": "APPROVED"})
	next(t, c, "hello")
	sha := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	offer := func(v string) map[string]any {
		return map[string]any{"type": "update", "version": v, "sha256": sha, "path": "/agent-api/setup/download"}
	}

	send(t, c, offer("1.1.0"))
	if s := next(t, c, "update-status"); s["state"] != "current" {
		t.Fatalf("same version: %v", s)
	}
	a.sem <- struct{}{} // a request in flight
	send(t, c, offer("1.2.0"))
	if s := next(t, c, "update-status"); s["state"] != "busy" {
		t.Fatalf("busy agent: %v", s)
	}
	<-a.sem
	send(t, c, offer("1.2.0"))
	if s := next(t, c, "update-status"); s["state"] != "installing" {
		t.Fatalf("idle agent: %v", s)
	}
	if o := <-installed; o.Version != "1.2.0" || o.SHA256 != sha {
		t.Fatalf("offer: %+v", o)
	}
	a.OnUpdate = nil
	send(t, c, offer("1.3.0"))
	if s := next(t, c, "update-status"); s["state"] != "unsupported" {
		t.Fatalf("service install: %v", s)
	}
}
