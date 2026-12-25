// Package pairing exchanges a one-time pairing code from the browser for this PC's agent credential, and stores it.
// The command line (tally-agent pair) and the setup wizard both pair through here.
package pairing

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"tallyconnector2/internal/config"
)

// Result is a successful pairing: the device name it was paired as, and the confirmation code the user types in the
// browser to approve it (not a secret: it only proves which PC is which).
type Result struct {
	DeviceName string
	VerifyCode string
}

// Error is the server refusing the pairing (expired or used code, too many tries), with its message.
type Error struct {
	Status  int
	Message string
}

func (e *Error) Error() string { return e.Message }

// Expired is whether the server refused the code itself (a new code from the browser is needed).
func (e *Error) Expired() bool { return e.Status == http.StatusUnauthorized }

var codeRe = regexp.MustCompile(`^[A-Z2-9]{4}-?[A-Z2-9]{4}$`)

// NormalizeCode upper-cases a typed code and puts its dash back; "" if it is not a pairing code.
func NormalizeCode(s string) string {
	s = strings.ToUpper(strings.Join(strings.Fields(s), ""))
	if !codeRe.MatchString(s) {
		return ""
	}
	s = strings.ReplaceAll(s, "-", "")
	return s[:4] + "-" + s[4:]
}

// Pair exchanges code at server for a credential and saves it with the settings (replacing any earlier pairing).
func Pair(ctx context.Context, server, code, name, version string, allowInsecure bool) (Result, error) {
	base, err := config.HTTPBase(server, allowInsecure)
	if err != nil {
		return Result{}, err
	}
	host, _ := os.Hostname()
	dev := strings.TrimSpace(name)
	if dev == "" {
		dev = host
	}
	body, _ := json.Marshal(map[string]string{"code": code, "deviceName": dev, "hostname": host, "machineId": MachineID(), "agentVersion": version})
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, base+"/agent-api/pair", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res, err := (&http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}).Do(req)
	if err != nil {
		return Result{}, fmt.Errorf("cannot reach %s: %w", base, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode != http.StatusOK {
		var e struct{ Message, Error string }
		_ = json.Unmarshal(raw, &e)
		msg := e.Message
		if msg == "" {
			msg = e.Error
		}
		if msg == "" {
			msg = res.Status
		}
		return Result{}, &Error{Status: res.StatusCode, Message: msg}
	}
	var p struct{ AgentID, Secret, VerifyCode, Status string }
	if err := json.Unmarshal(raw, &p); err != nil || p.AgentID == "" || p.Secret == "" {
		return Result{}, errors.New("unexpected answer from the server")
	}
	cfg, _ := config.Load()
	cfg.Server, cfg.AgentID, cfg.DeviceName, cfg.VerifyCode, cfg.AllowInsecure = server, p.AgentID, dev, p.VerifyCode, allowInsecure
	if err := config.SaveSecret(p.Secret); err != nil {
		return Result{}, err
	}
	if err := config.Save(cfg); err != nil {
		return Result{}, err
	}
	return Result{DeviceName: dev, VerifyCode: p.VerifyCode}, nil
}

// MachineID is a hash of the Windows MachineGuid (never the GUID itself).
func MachineID() string {
	h := sha256.Sum256([]byte(rawMachineID()))
	return hex.EncodeToString(h[:16])
}
