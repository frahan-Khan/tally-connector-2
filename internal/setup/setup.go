// Package setup installs, upgrades, repairs and removes the per-user Local Tally Agent: no administrator rights,
// nothing outside this Windows user's profile. The GUI (cmd/tally-setup) drives it; tests drive it with a fake
// registry and temporary folders.
//
//	%LOCALAPPDATA%\Programs\ExcelTallyConnector\ExcelTallyConnector.exe         the agent (up to 1.3.x: tally-agent.exe)
//	%LOCALAPPDATA%\Programs\ExcelTallyConnector\ExcelTallyConnectorSetup.exe    copy of the setup (repair, uninstall)
//	%LOCALAPPDATA%\ExcelTallyConnector\                                         settings, credential (DPAPI), journal, log
//	HKCU\...\Run                       ExcelTallyConnector = "<agent>" background     start at sign-in
//	HKCU\...\Uninstall\ExcelTallyConnector                                      Apps & features entry
package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"tallyconnector2/internal/config"
)

const (
	ProductName  = "Excel to Tally Connector"
	Publisher    = "Excel to TallyPrime Importer"
	SetupExe     = "ExcelTallyConnectorSetup.exe"
	RunKey       = `Software\Microsoft\Windows\CurrentVersion\Run`
	RunValue     = "ExcelTallyConnector"
	UninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\ExcelTallyConnector`
)

// Registry is the part of HKEY_CURRENT_USER the setup uses.
type Registry interface {
	GetString(key, name string) (string, error)
	SetString(key, name, value string) error
	SetDWord(key, name string, value uint32) error
	DeleteValue(key, name string) error
	DeleteKey(key string) error
}

// Layout is where this Windows user's install lives.
type Layout struct{ LocalAppData string }

func (l Layout) InstallDir() string { return config.InstallDir(l.LocalAppData) }
func (l Layout) DataDir() string    { return config.DataDir(l.LocalAppData) }
func (l Layout) AgentPath() string  { return filepath.Join(l.InstallDir(), config.AgentExe) }
func (l Layout) SetupPath() string  { return filepath.Join(l.InstallDir(), SetupExe) }

// LegacyAgentPath is where this project's own versions up to 1.3.x put the agent, in the same folder.
func (l Layout) LegacyAgentPath() string { return filepath.Join(l.InstallDir(), config.LegacyAgentExe) }

// agentPaths are both: an install from before the rename is upgraded, stopped and removed the same way.
func (l Layout) agentPaths() []string { return []string{l.AgentPath(), l.LegacyAgentPath()} }

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// stopAll stops this install's agent under its current and its pre-1.4 file name. Processes are matched by full path
// inside this install's own folder, so no other program is ever stopped.
func stopAll(l Layout, h Hooks) bool {
	ok := true
	for _, p := range l.agentPaths() {
		if !h.StopAgent(p) {
			ok = false
		}
	}
	return ok
}

// RunCommand is the sign-in command line: the agent, hidden, for this user.
func (l Layout) RunCommand() string { return `"` + l.AgentPath() + `" background` }

// Installed describes what is on this PC already.
type Installed struct {
	Present bool   // the agent file and its Apps & features entry exist
	Version string // its version, "" when unknown
}

// Detect reports the current per-user install.
func Detect(l Layout, reg Registry) Installed {
	v, err := reg.GetString(UninstallKey, "DisplayVersion")
	return Installed{Present: err == nil && (exists(l.AgentPath()) || exists(l.LegacyAgentPath())), Version: strings.TrimSpace(v)}
}

// Action is what running this setup would do.
type Action int

const (
	Fresh Action = iota
	Upgrade
	Repair
	Downgrade // a newer version is installed: refused unless forced
)

// Plan decides the action from what is installed and this setup's version.
func Plan(in Installed, version string) Action {
	switch {
	case !in.Present:
		return Fresh
	case in.Version == version:
		return Repair
	case newer(in.Version, version):
		return Downgrade
	default:
		return Upgrade
	}
}

var codeInName = regexp.MustCompile(`(?i)setup[-_ ]([A-Z2-9]{4})-?([A-Z2-9]{4})(?:[^A-Z0-9]|$)`)

// CodeFromFilename finds the one-time pairing code the website put in the setup's file name when it was downloaded
// (ExcelTallyConnectorSetup-ABCD-EFGH.exe, also after a browser adds " (1)"). "" when there is none.
func CodeFromFilename(path string) string {
	m := codeInName.FindStringSubmatch(filepath.Base(path))
	if m == nil {
		return ""
	}
	return strings.ToUpper(m[1] + "-" + m[2])
}

// Hooks are the Windows actions the steps need, replaced in tests.
type Hooks struct {
	StopAgent  func(agentExe string) bool // stop the running agent; false if it would not stop
	StartAgent func(agentExe string) error
}

// Install puts agent (the binary bytes) and a copy of setupExe in place, registers start-at-sign-in and the Apps &
// features entry, and starts the agent. Pairing is separate (it needs the server). On a fresh install a failure undoes
// every step; on an upgrade or repair the previous files are restored.
func Install(l Layout, reg Registry, h Hooks, agent []byte, setupExe, version string) (err error) {
	if len(agent) == 0 {
		return errors.New("this setup does not contain the agent (build it with build-setup.ps1)")
	}
	fresh := !Detect(l, reg).Present
	if !stopAll(l, h) {
		return errors.New("the connector that is running on this PC could not be stopped. Restart Windows and run the setup again")
	}
	var undo []func()
	defer func() {
		if err != nil {
			for i := len(undo) - 1; i >= 0; i-- {
				undo[i]()
			}
		}
	}()
	if err := os.MkdirAll(l.InstallDir(), 0o755); err != nil {
		return fmt.Errorf("could not create %s: %w", l.InstallDir(), err)
	}
	if fresh {
		undo = append(undo, func() { _ = os.RemoveAll(l.InstallDir()) })
	}
	if err := replaceFile(l.AgentPath(), agent, &undo); err != nil {
		return fmt.Errorf("could not install the agent: %w", err)
	}
	if setupExe != "" && !samePath(setupExe, l.SetupPath()) {
		b, err := os.ReadFile(setupExe)
		if err != nil {
			return fmt.Errorf("could not read the setup: %w", err)
		}
		if err := replaceFile(l.SetupPath(), b, &undo); err != nil {
			return fmt.Errorf("could not keep a copy of the setup: %w", err)
		}
	}
	if err := os.MkdirAll(l.DataDir(), 0o700); err != nil {
		return fmt.Errorf("could not create %s: %w", l.DataDir(), err)
	}
	if err := reg.SetString(RunKey, RunValue, l.RunCommand()); err != nil {
		return fmt.Errorf("could not register automatic start: %w", err)
	}
	if fresh {
		undo = append(undo, func() { _ = reg.DeleteValue(RunKey, RunValue) })
	}
	if err := writeUninstallEntry(l, reg, version, len(agent)); err != nil {
		return fmt.Errorf("could not register in Apps & features: %w", err)
	}
	if fresh {
		undo = append(undo, func() { _ = reg.DeleteKey(UninstallKey) })
	}
	if err := h.StartAgent(l.AgentPath()); err != nil {
		return fmt.Errorf("installed, but the connector could not be started: %w", err)
	}
	// the previous version, kept until now to restore it on failure, and the agent file of versions up to 1.3.x
	for _, p := range []string{l.AgentPath() + ".old", l.SetupPath() + ".old", l.LegacyAgentPath(), l.LegacyAgentPath() + ".old"} {
		_ = os.Remove(p)
	}
	return nil
}

func writeUninstallEntry(l Layout, reg Registry, version string, size int) error {
	setup := `"` + l.SetupPath() + `"`
	for name, v := range map[string]string{
		"DisplayName": ProductName, "DisplayVersion": version, "Publisher": Publisher, "DisplayIcon": l.AgentPath(),
		"InstallLocation": l.InstallDir(), "UninstallString": setup + " /uninstall", "QuietUninstallString": setup + " /uninstall /quiet",
		"ModifyPath": setup + " /repair",
	} {
		if err := reg.SetString(UninstallKey, name, v); err != nil {
			return err
		}
	}
	for name, v := range map[string]uint32{"NoModify": 0, "NoRepair": 0, "EstimatedSize": uint32(size/1024 + 1024)} {
		if err := reg.SetDWord(UninstallKey, name, v); err != nil {
			return err
		}
	}
	return nil
}

// Uninstall stops the agent and removes its files, its start-at-sign-in entry, its Apps & features entry and its data
// (credential, journal, log). The setup copy that is running is removed by the caller after it exits (see cmd).
func Uninstall(l Layout, reg Registry, h Hooks) error {
	if !stopAll(l, h) {
		return errors.New("the connector could not be stopped. Restart Windows and try again")
	}
	_ = reg.DeleteValue(RunKey, RunValue)
	_ = reg.DeleteKey(UninstallKey)
	var errs []error
	for _, p := range []string{l.AgentPath(), l.AgentPath() + ".old", l.LegacyAgentPath(), l.LegacyAgentPath() + ".old"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	if err := os.RemoveAll(l.DataDir()); err != nil {
		errs = append(errs, err)
	}
	entries, _ := os.ReadDir(l.InstallDir())
	for _, e := range entries {
		if !strings.EqualFold(e.Name(), SetupExe) {
			_ = os.RemoveAll(filepath.Join(l.InstallDir(), e.Name()))
		}
	}
	_ = os.Remove(l.InstallDir()) // fails while the setup copy is still there; the caller deletes it last
	return errors.Join(errs...)
}

// replaceFile writes b to path through a temporary file, keeping the previous file as path.old so that undo can
// restore it if a later step fails.
func replaceFile(path string, b []byte, undo *[]func()) error {
	tmp := path + ".new"
	if err := os.WriteFile(tmp, b, 0o755); err != nil {
		return err
	}
	old := path + ".old"
	_ = os.Remove(old)
	hadOld := os.Rename(path, old) == nil
	if err := os.Rename(tmp, path); err != nil {
		if hadOld {
			_ = os.Rename(old, path)
		}
		_ = os.Remove(tmp)
		return err
	}
	*undo = append(*undo, func() {
		_ = os.Remove(path)
		if hadOld {
			_ = os.Rename(old, path)
		}
	})
	return nil
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func newer(a, b string) bool {
	pa, pb := parse(a), parse(b)
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

func parse(v string) [3]int {
	var out [3]int
	fmt.Sscanf(v, "%d.%d.%d", &out[0], &out[1], &out[2])
	return out
}

// Leftovers lists what of this install is still present after Uninstall (empty: fully removed). The running setup
// copy in the install folder is not counted: the caller deletes it last.
func Leftovers(l Layout, reg Registry) []string {
	var left []string
	if v, err := reg.GetString(RunKey, RunValue); err == nil && v != "" {
		left = append(left, "the sign-in startup entry")
	}
	if _, err := reg.GetString(UninstallKey, "DisplayName"); err == nil {
		left = append(left, "the Installed apps entry")
	}
	for _, p := range l.agentPaths() {
		if exists(p) {
			left = append(left, p)
		}
	}
	if _, err := os.Stat(l.DataDir()); err == nil {
		left = append(left, l.DataDir())
	}
	entries, _ := os.ReadDir(l.InstallDir())
	for _, e := range entries {
		if !strings.EqualFold(e.Name(), SetupExe) && !strings.EqualFold(e.Name(), config.AgentExe) && !strings.EqualFold(e.Name(), config.LegacyAgentExe) {
			left = append(left, filepath.Join(l.InstallDir(), e.Name()))
		}
	}
	return left
}
