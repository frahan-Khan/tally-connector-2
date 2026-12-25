// Package link keeps the agent's outbound WebSocket to the cloud importer and serves its requests.
package link

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"tallyconnector2/internal/discovery"
	"tallyconnector2/internal/journal"
	"tallyconnector2/internal/tally"
)

const (
	silenceLimit   = 90 * time.Second // the server pings every 20 s
	inventoryEvery = 60 * time.Second
	maxMessage     = 32 << 20
	maxParallel    = 4
)

type Agent struct {
	URL      string // wss://host/agent-ws
	AgentID  string
	Secret   string
	Version  string
	Ports    []int
	Discover bool
	Tally    *tally.Client
	Journal  *journal.Journal
	Log      *slog.Logger
	// OnStatus is told the device status the server reports (PENDING, APPROVED).
	OnStatus func(string)
	// OnLink is told when the link to the server opens (true) or closes (false).
	OnLink func(bool)
	// OnInventory is told the TallyPrime instances and companies last sent to the server.
	OnInventory func([]Instance)
	// OnUpdate installs an update the server offers. It is called only while no request is in flight, and reports
	// its progress (downloading, installing, failed: ...) through report. Nil: this install cannot update itself.
	OnUpdate func(ctx context.Context, offer UpdateOffer, report func(state, detail string))
	// ConfirmRemoval asks the person at this PC whether the website may remove the connector (true: yes).
	// StartRemoval starts the uninstaller, which reports the result to the server itself. Nil: cannot remove itself.
	ConfirmRemoval func() bool
	StartRemoval   func(removalID string) error

	updating     atomic.Bool
	removing     atomic.Bool
	closing      atomic.Bool // removal confirmed: TallyPrime requests are refused
	removalMu    sync.Mutex
	removalReply map[string]chan removalMsg

	portMu   sync.Mutex
	portLock map[int]*sync.Mutex
	sem      chan struct{}
}

// Rejected is returned by Run when the server refuses the credential (revoked or unknown device).
var Rejected = errors.New("the server rejected this device's credential (revoked or unpaired): pair again")

// Run connects and reconnects with backoff until ctx ends. It returns Rejected if the server refuses the credential.
func (a *Agent) Run(ctx context.Context) error {
	a.portLock = map[int]*sync.Mutex{}
	a.sem = make(chan struct{}, maxParallel)
	backoff := time.Second
	rejections := 0
	for ctx.Err() == nil {
		start := time.Now()
		err := a.session(ctx)
		if ctx.Err() != nil {
			return nil
		}
		var re *rejectedErr
		if errors.As(err, &re) {
			rejections++
			a.Log.Error("server rejected the credential", "status", re.status)
			if rejections >= 3 {
				return Rejected
			}
		} else {
			rejections = 0
			a.Log.Warn("link to the server closed", "err", err)
		}
		if time.Since(start) > 2*time.Minute {
			backoff = time.Second
		}
		wait := backoff + time.Duration(rand.Int64N(int64(backoff/2)+1))
		a.Log.Info("reconnecting", "in", wait.Round(time.Millisecond).String())
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
		backoff = min(backoff*2, time.Minute)
	}
	return nil
}

type rejectedErr struct{ status int }

func (e *rejectedErr) Error() string { return fmt.Sprintf("handshake rejected (HTTP %d)", e.status) }

type conn struct {
	ws        *websocket.Conn
	mu        sync.Mutex
	lastHeard time.Time
}

func (c *conn) send(ctx context.Context, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	wctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return c.ws.Write(wctx, websocket.MessageText, b)
}

func (a *Agent) session(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	h := http.Header{}
	h.Set("Authorization", "Bearer "+a.AgentID+"."+a.Secret)
	h.Set("User-Agent", "tally-connector-2-agent/"+a.Version)
	dctx, dcancel := context.WithTimeout(ctx, 20*time.Second)
	ws, res, err := websocket.Dial(dctx, a.URL, &websocket.DialOptions{HTTPHeader: h, HTTPClient: &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}})
	dcancel()
	if err != nil {
		if res != nil && (res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden) {
			return &rejectedErr{status: res.StatusCode}
		}
		return err
	}
	ws.SetReadLimit(maxMessage)
	c := &conn{ws: ws, lastHeard: time.Now()}
	defer ws.CloseNow()
	a.Log.Info("connected to the server", "url", a.URL)
	if a.OnLink != nil {
		a.OnLink(true)
		defer a.OnLink(false)
	}

	approved := make(chan struct{}, 1)
	go a.watch(ctx, c, cancel, approved)

	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			if s := websocket.CloseStatus(err); s == 4403 {
				return &rejectedErr{status: 4403}
			}
			return err
		}
		c.mu.Lock()
		c.lastHeard = time.Now()
		c.mu.Unlock()
		var m map[string]any
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m["type"] {
		case "welcome":
			_ = c.send(ctx, map[string]any{"type": "hello", "agentVersion": a.Version, "hostname": hostname(), "os": runtime.GOOS})
			a.status(m, approved)
		case "status":
			a.status(m, approved)
		case "ping":
			_ = c.send(ctx, map[string]any{"type": "pong", "at": time.Now().UTC().Format(time.RFC3339)})
		case "update":
			var offer UpdateOffer
			if json.Unmarshal(data, &offer) == nil {
				go a.update(ctx, c, offer)
			}
		case "inventory-request":
			go a.sendInventory(ctx, c, true)
		case "uninstall", "uninstall-go", "uninstall-cancel":
			a.removalMessage(ctx, c, data)
		case "tally", "result":
			var req Request
			if json.Unmarshal(data, &req) != nil || req.RequestID == "" {
				continue
			}
			if req.Type == "tally" && a.closing.Load() {
				_ = c.send(ctx, fail(req, false, "The connector on this PC is being removed."))
				continue
			}
			go func() {
				a.sem <- struct{}{}
				defer func() { <-a.sem }()
				resp := a.Handle(ctx, req)
				if err := c.send(ctx, resp); err != nil {
					a.Log.Warn("could not deliver a response; the server can ask for it again", "requestId", req.RequestID, "err", err)
				}
			}()
		}
	}
}

func (a *Agent) status(m map[string]any, approved chan struct{}) {
	s, _ := m["status"].(string)
	if a.OnStatus != nil {
		a.OnStatus(s)
	}
	if s == "APPROVED" {
		select {
		case approved <- struct{}{}:
		default:
		}
	}
}

// watch closes a silent link and sends the inventory again when it changes.
func (a *Agent) watch(ctx context.Context, c *conn, cancel context.CancelFunc, approved chan struct{}) {
	t := time.NewTicker(inventoryEvery)
	defer t.Stop()
	quick := time.NewTicker(5 * time.Second)
	defer quick.Stop()
	isApproved := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-approved:
			isApproved = true
		case <-quick.C:
			c.mu.Lock()
			silent := time.Since(c.lastHeard)
			c.mu.Unlock()
			if silent > silenceLimit {
				a.Log.Warn("no message from the server; reconnecting", "silentFor", silent.Round(time.Second).String())
				cancel()
				return
			}
		case <-t.C:
			if isApproved {
				a.sendInventory(ctx, c, false)
			}
		}
	}
}

var (
	lastInvMu sync.Mutex
	lastInv   string
)

func (a *Agent) sendInventory(ctx context.Context, c *conn, force bool) {
	inv := a.Inventory(ctx)
	b, _ := json.Marshal(inv)
	lastInvMu.Lock()
	same := string(b) == lastInv
	lastInv = string(b)
	lastInvMu.Unlock()
	if same && !force {
		return
	}
	if a.OnInventory != nil {
		a.OnInventory(inv)
	}
	if err := c.send(ctx, map[string]any{"type": "inventory", "instances": inv}); err != nil {
		a.Log.Warn("could not send the inventory", "err", err)
	}
}

func hostname() string {
	h, _ := os.Hostname()
	return h
}

// Instance is one TallyPrime endpoint on this PC as reported to the server.
type Instance struct {
	Port      int                 `json:"port"`
	Ambiguous bool                `json:"ambiguous"`
	Connected bool                `json:"connected"`
	Message   string              `json:"message"`
	Processes []discovery.Process `json:"processes"`
	Companies []tally.Company     `json:"companies"`
}

// Inventory finds TallyPrime instances (discovered tally.exe ports and configured ports) and their open companies.
func (a *Agent) Inventory(ctx context.Context) []Instance {
	eps, err := discovery.Discover(a.Ports, a.Discover)
	if err != nil {
		a.Log.Warn("discovery failed; checking configured ports only", "err", err)
		eps = nil
		for _, p := range a.Ports {
			eps = append(eps, discovery.Endpoint{Port: p})
		}
	}
	configured := map[int]bool{}
	for _, p := range a.Ports {
		configured[p] = true
	}
	out := []Instance{}
	for _, e := range eps {
		in := Instance{Port: e.Port, Processes: e.Tally, Companies: []tally.Company{}}
		if len(in.Processes) == 0 {
			in.Processes = e.Listeners
		}
		if in.Processes == nil {
			in.Processes = []discovery.Process{}
		}
		if e.Ambiguous() {
			in.Ambiguous = true
			in.Message = fmt.Sprintf("More than one process is listening on port %d of this PC; requests could reach either, so it is not used.", e.Port)
			out = append(out, in)
			continue
		}
		cs, err := a.Tally.Companies(ctx, e.Port, 5*time.Second)
		if err != nil {
			if !configured[e.Port] {
				continue // a tally.exe port that does not speak XML (licence, ODBC...)
			}
			in.Message = err.Error()
		} else {
			in.Connected, in.Companies = true, cs
		}
		out = append(out, in)
	}
	return out
}
