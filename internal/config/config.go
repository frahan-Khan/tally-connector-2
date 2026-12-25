// Package config stores the agent's settings and its (DPAPI-protected) credential.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"tallyconnector2/internal/secure"
)

type Config struct {
	Server     string `json:"server"`     // https://importer.example.com
	AgentID    string `json:"agentId"`    // issued at pairing
	DeviceName string `json:"deviceName"` //
	Ports      []int  `json:"ports"`      // ports always checked (besides discovered tally.exe ports)
	Discover   bool   `json:"discover"`   // find tally.exe ports automatically
	// AllowInsecure permits ws:// to a non-loopback server (never needed in production; for isolated tests only).
	AllowInsecure bool `json:"allowInsecure,omitempty"`
	// VerifyCode is shown until the device is approved in the browser (it is not a secret: it only confirms which PC is which).
	VerifyCode string `json:"verifyCode,omitempty"`
}

// Dir is where the agent keeps its files: TALLY_AGENT_HOME; else, for the per-user install made by the setup,
// %LOCALAPPDATA%\ExcelTallyConnector; else %ProgramData%\ExcelTallyConnector (the service install).
func Dir() string {
	if override.dir != "" {
		return override.dir
	}
	if d := os.Getenv("TALLY_AGENT_HOME"); d != "" {
		return d
	}
	if d := PerUserDataDir(); d != "" {
		return d
	}
	if runtime.GOOS == "windows" {
		if pd := os.Getenv("ProgramData"); pd != "" {
			return ServiceDataDir(pd)
		}
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".excel-tally-connector")
}

func Ensure() (string, error) {
	d := Dir()
	created := false
	if _, err := os.Stat(d); errors.Is(err, os.ErrNotExist) {
		created = true
	}
	if err := os.MkdirAll(d, 0o700); err != nil {
		return "", fmt.Errorf("cannot create %s (run as administrator?): %w", d, err)
	}
	if created && os.Getenv("TALLY_AGENT_HOME") == "" && !PerUser() { // the per-user folder is already private to its user
		if err := secure.RestrictDir(d); err != nil {
			return "", fmt.Errorf("cannot restrict access to %s: %w", d, err)
		}
	}
	return d, nil
}

func Load() (Config, error) {
	c := Config{Discover: true, Ports: []int{9000}}
	b, err := os.ReadFile(filepath.Join(Dir(), "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	err = json.Unmarshal(b, &c)
	return c, err
}

func Save(c Config) error {
	d, err := Ensure()
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return writeAtomic(filepath.Join(d, "config.json"), b)
}

func SaveSecret(secret string) error {
	d, err := Ensure()
	if err != nil {
		return err
	}
	enc, err := secure.Protect([]byte(secret), PerUser())
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(d, "credential.bin"), enc)
}

func LoadSecret() (string, error) {
	enc, err := os.ReadFile(filepath.Join(Dir(), "credential.bin"))
	if err != nil {
		return "", errors.New("this PC is not paired: run 'tally-agent pair --server <url> --code <code>'")
	}
	b, err := secure.Unprotect(enc)
	if err != nil {
		return "", fmt.Errorf("cannot read the stored credential: %w", err)
	}
	return string(b), nil
}

func Forget() error {
	err := os.Remove(filepath.Join(Dir(), "credential.bin"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func writeAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// SocketURL turns the server address into the agent WebSocket URL, refusing plain ws:// except to this PC.
func SocketURL(server string, allowInsecure bool) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(server), "/"))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid server address %q", server)
	}
	switch u.Scheme {
	case "https", "wss":
		u.Scheme = "wss"
	case "http", "ws":
		if !allowInsecure && !Loopback(u.Hostname()) {
			return "", errors.New("the server must use https:// (encrypted); plain http is only allowed for a server on this PC")
		}
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/agent-ws"
	return u.String(), nil
}

// HTTPBase is the server's https:// (or loopback http://) base URL for the pairing call.
func HTTPBase(server string, allowInsecure bool) (string, error) {
	ws, err := SocketURL(server, allowInsecure)
	if err != nil {
		return "", err
	}
	s := strings.TrimSuffix(ws, "/agent-ws")
	if strings.HasPrefix(s, "wss://") {
		return "https://" + strings.TrimPrefix(s, "wss://"), nil
	}
	return "http://" + strings.TrimPrefix(s, "ws://"), nil
}

func Loopback(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}
