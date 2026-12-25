package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"tallyconnector2/internal/config"
	"tallyconnector2/internal/link"
	"tallyconnector2/internal/winutil"
)

// background runs the agent hidden for this Windows user, as the setup starts it (at sign-in, through the user's Run
// key, and right after installing). One per user; it stops when the setup asks (to upgrade or uninstall), and it
// restarts the agent itself if the agent stops for any reason, so it needs no service and no administrator rights.
func background() error {
	inst, err := winutil.Acquire()
	if errors.Is(err, winutil.ErrRunning) {
		return nil
	}
	if err != nil {
		return err
	}
	defer inst.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { inst.WaitStop(); cancel() }()
	log, closeLog := logger(false)
	defer closeLog()
	log.Info("agent started in the background", "version", version, "dataDir", config.Dir())
	supervise(ctx, log, func(ctx context.Context) error {
		a, closeAgent, err := newAgent(log, "", false)
		if err != nil {
			return err
		}
		defer closeAgent()
		return a.Run(ctx)
	})
	log.Info("agent stopped")
	return nil
}

// supervise runs run until ctx ends, starting it again after an error or a crash with a growing pause (5 s to 5 min;
// 5 min after the server refused the credential, until the setup pairs this PC again).
func supervise(ctx context.Context, log *slog.Logger, run func(context.Context) error) {
	backoff := 5 * time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := safely(ctx, run)
		if ctx.Err() != nil {
			return
		}
		wait := backoff
		if errors.Is(err, link.Rejected) {
			currentState().set(func(s *agentState) { s.Status, s.Connected = "REJECTED", false })
			wait = 5 * time.Minute
		}
		if time.Since(start) > 10*time.Minute {
			backoff = 5 * time.Second
		} else {
			backoff = min(backoff*2, 5*time.Minute)
		}
		log.Warn("agent stopped; starting it again", "err", err, "in", wait.String())
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
}

func safely(ctx context.Context, run func(context.Context) error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("agent crashed: %v", r)
		}
	}()
	return run(ctx)
}

// agentState is written to state.json in the data folder for the setup wizard, which shows the user what the agent
// is doing (connected, waiting for approval, TallyPrime found). It holds nothing secret.
type agentState struct {
	Version   string    `json:"version"`
	Connected bool      `json:"connected"`
	Status    string    `json:"status,omitempty"` // PENDING, APPROVED, REJECTED
	Instances int       `json:"instances"`
	Companies []string  `json:"companies"`
	Update    string    `json:"update,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

type stateFile struct {
	mu sync.Mutex
	s  agentState
}

var (
	stateOnce sync.Once
	state     *stateFile
)

func currentState() *stateFile {
	stateOnce.Do(func() { state = &stateFile{s: agentState{Version: version, Companies: []string{}}} })
	return state
}

func (f *stateFile) set(change func(*agentState)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(&f.s)
	f.s.UpdatedAt = time.Now().UTC()
	b, _ := json.MarshalIndent(f.s, "", "  ")
	path := filepath.Join(config.Dir(), "state.json")
	if os.WriteFile(path+".tmp", b, 0o600) == nil {
		_ = os.Rename(path+".tmp", path)
	}
}

// observe wires the agent's events into state.json.
func observe(a *link.Agent, log *slog.Logger, verifyCode string) {
	st := currentState()
	a.OnLink = func(up bool) { st.set(func(s *agentState) { s.Connected = up }) }
	a.OnStatus = func(status string) {
		st.set(func(s *agentState) { s.Status = status })
		if status == "PENDING" {
			log.Warn("waiting for approval in the browser", "confirmationCode", verifyCode)
		} else {
			log.Info("device status", "status", status)
		}
	}
	a.OnInventory = func(inv []link.Instance) {
		var names []string
		n := 0
		for _, in := range inv {
			if in.Connected {
				n++
			}
			for _, c := range in.Companies {
				names = append(names, c.Name)
			}
		}
		st.set(func(s *agentState) { s.Instances, s.Companies = n, append([]string{}, names...) })
	}
}
