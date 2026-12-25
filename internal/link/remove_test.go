package link

import (
	"context"
	"testing"
	"time"
)

const rid = "11111111-2222-3333-4444-555555555555"

func TestRemovalExchange(t *testing.T) {
	srv, url := startServer(t)
	a := newAgent(t, url)
	answer := make(chan bool, 4)
	started := make(chan string, 4)
	a.ConfirmRemoval = func() bool { return <-answer }
	a.StartRemoval = func(id string) error { started <- id; return nil }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.Run(ctx)
	c := <-srv.conns
	send(t, c, map[string]any{"type": "welcome", "status": "APPROVED"})
	next(t, c, "hello")

	expect := func(state string) map[string]any {
		t.Helper()
		m := next(t, c, "uninstall-status")
		if m["state"] != state || m["removalId"] != rid {
			t.Fatalf("want %s, got %v", state, m)
		}
		return m
	}

	// 1. declined at the PC: nothing starts
	send(t, c, map[string]any{"type": "uninstall", "removalId": rid})
	expect("awaiting-confirmation")
	answer <- false
	expect("declined")

	// 2. confirmed, but the server cancels (an import started): nothing starts, requests work again
	send(t, c, map[string]any{"type": "uninstall", "removalId": rid})
	expect("awaiting-confirmation")
	answer <- true
	expect("confirmed")
	r := request(t, c, map[string]any{"type": "tally", "requestId": "R1", "purpose": "read", "port": 1, "xml": "<ENVELOPE/>"})
	if r["error"] != "The connector on this PC is being removed." || r["sent"] != false {
		t.Fatalf("while closing: %v", r)
	}
	send(t, c, map[string]any{"type": "uninstall-cancel", "removalId": rid, "reason": "An import started through this PC."})
	expect("cancelled")
	if a.closing.Load() {
		t.Fatal("still refusing requests after a cancelled removal")
	}

	// 3. confirmed and go: the uninstaller starts with the removal id
	send(t, c, map[string]any{"type": "uninstall", "removalId": rid})
	expect("awaiting-confirmation")
	answer <- true
	expect("confirmed")
	send(t, c, map[string]any{"type": "uninstall-go", "removalId": rid})
	expect("uninstalling")
	select {
	case id := <-started:
		if id != rid {
			t.Fatalf("started with %q", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("uninstaller not started")
	}
	if !a.closing.Load() {
		t.Fatal("requests must stay refused once the uninstaller runs")
	}
}

func TestRemovalUnsupportedAndMalformed(t *testing.T) {
	srv, url := startServer(t)
	a := newAgent(t, url) // a service install: no ConfirmRemoval / StartRemoval
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.Run(ctx)
	c := <-srv.conns
	send(t, c, map[string]any{"type": "welcome", "status": "APPROVED"})
	next(t, c, "hello")
	send(t, c, map[string]any{"type": "uninstall", "removalId": "../../bad"}) // ignored
	send(t, c, map[string]any{"type": "uninstall", "removalId": rid})
	if m := next(t, c, "uninstall-status"); m["state"] != "unsupported" || m["removalId"] != rid {
		t.Fatalf("got %v", m)
	}
}

func TestRemovalWithoutGoIsCancelled(t *testing.T) {
	old := removalGoWithin
	removalGoWithin = 200 * time.Millisecond
	defer func() { removalGoWithin = old }()
	srv, url := startServer(t)
	a := newAgent(t, url)
	a.ConfirmRemoval = func() bool { return true }
	a.StartRemoval = func(string) error { t.Error("must not start without the server's go-ahead"); return nil }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.Run(ctx)
	c := <-srv.conns
	send(t, c, map[string]any{"type": "welcome", "status": "APPROVED"})
	next(t, c, "hello")
	send(t, c, map[string]any{"type": "uninstall", "removalId": rid})
	for _, want := range []string{"awaiting-confirmation", "confirmed", "cancelled"} {
		if m := next(t, c, "uninstall-status"); m["state"] != want {
			t.Fatalf("want %s, got %v", want, m)
		}
	}
}
