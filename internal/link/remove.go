package link

import (
	"context"
	"encoding/json"
	"regexp"
	"time"
)

// The server's "Remove Connector" exchange. The website cannot uninstall software by itself:
//
//	server "uninstall"      -> agent asks the person at this PC (ConfirmRemoval); "awaiting-confirmation", then "declined" or "confirmed"
//	server "uninstall-go"   -> the server found no import running; the agent stops taking requests and starts the uninstaller
//	server "uninstall-cancel" (an import started meanwhile) -> nothing is removed
//
// The uninstaller reports the verified result to the server itself (the agent is stopped by then).

var removalIDRe = regexp.MustCompile(`^[0-9a-fA-F-]{36}$`)

// removalGoWithin is how long the agent waits for the server's go-ahead after the person confirmed.
var removalGoWithin = 30 * time.Second

type removalMsg struct {
	Type      string `json:"type"`
	RemovalID string `json:"removalId"`
	Reason    string `json:"reason"`
}

func (a *Agent) removalMessage(ctx context.Context, c *conn, data []byte) {
	var m removalMsg
	if json.Unmarshal(data, &m) != nil || !removalIDRe.MatchString(m.RemovalID) {
		return
	}
	if m.Type == "uninstall" {
		go a.remove(ctx, c, m.RemovalID)
		return
	}
	a.removalMu.Lock()
	ch := a.removalReply[m.RemovalID]
	a.removalMu.Unlock()
	if ch != nil {
		select {
		case ch <- m:
		default:
		}
	}
}

func (a *Agent) remove(ctx context.Context, c *conn, id string) {
	report := func(state, detail string) {
		_ = c.send(ctx, map[string]any{"type": "uninstall-status", "removalId": id, "state": state, "detail": detail})
	}
	switch {
	case a.ConfirmRemoval == nil || a.StartRemoval == nil:
		report("unsupported", "This connector was installed by an administrator as a Windows service, so it cannot remove itself. Remove it on that PC from an administrator command prompt (tally-agent uninstall-service), then Revoke it here.")
		return
	case a.Busy():
		report("busy", "An import is in progress on this PC. Nothing was removed; try again when it has finished.")
		return
	case !a.removing.CompareAndSwap(false, true):
		report("busy", "A removal is already being confirmed on this PC.")
		return
	}
	defer a.removing.Store(false)
	reply := make(chan removalMsg, 1)
	a.removalMu.Lock()
	if a.removalReply == nil {
		a.removalReply = map[string]chan removalMsg{}
	}
	a.removalReply[id] = reply
	a.removalMu.Unlock()
	defer func() {
		a.removalMu.Lock()
		delete(a.removalReply, id)
		a.removalMu.Unlock()
	}()

	report("awaiting-confirmation", "")
	a.Log.Info("the website asked to remove the connector; asking the person at this PC")
	if !a.ConfirmRemoval() {
		report("declined", "The removal was declined on that PC, or nobody answered there within 2 minutes. Nothing was removed.")
		return
	}
	if a.Busy() {
		report("busy", "An import started on this PC. Nothing was removed; try again when it has finished.")
		return
	}
	a.closing.Store(true) // no new TallyPrime request from here on
	report("confirmed", "")
	select {
	case m := <-reply:
		if m.Type != "uninstall-go" {
			a.closing.Store(false)
			report("cancelled", "Nothing was removed: "+m.Reason)
			return
		}
	case <-time.After(removalGoWithin):
		a.closing.Store(false)
		report("cancelled", "The website did not confirm the removal in time. Nothing was removed.")
		return
	case <-ctx.Done():
		a.closing.Store(false)
		return
	}
	if err := a.StartRemoval(id); err != nil {
		a.closing.Store(false)
		a.Log.Error("could not start the uninstaller", "err", err)
		report("failed", "The uninstaller could not be started on that PC: "+err.Error()+". Nothing was removed.")
		return
	}
	a.Log.Info("uninstaller started")
	report("uninstalling", "")
}
