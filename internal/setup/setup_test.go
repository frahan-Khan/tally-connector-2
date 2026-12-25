package setup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeReg map[string]any

func (r fakeReg) GetString(key, name string) (string, error) {
	if v, ok := r[key+`\`+name].(string); ok {
		return v, nil
	}
	return "", errors.New("not found")
}
func (r fakeReg) SetString(key, name, value string) error { r[key+`\`+name] = value; return nil }
func (r fakeReg) SetDWord(key, name string, v uint32) error {
	r[key+`\`+name] = v
	return nil
}
func (r fakeReg) DeleteValue(key, name string) error { delete(r, key+`\`+name); return nil }
func (r fakeReg) DeleteKey(key string) error {
	for k := range r {
		if strings.HasPrefix(k, key+`\`) {
			delete(r, k)
		}
	}
	return nil
}

type fakeAgent struct{ running, stops, starts int }

func (f *fakeAgent) hooks() Hooks {
	return Hooks{
		// one stop round per install or uninstall (each round stops the current and the pre-1.4 file name)
		StopAgent: func(p string) bool {
			if strings.HasSuffix(p, "ExcelTallyConnector.exe") {
				f.stops++
			}
			f.running = 0
			return true
		},
		StartAgent: func(string) error { f.starts++; f.running = 1; return nil },
	}
}

func setupFile(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "ExcelTallyConnectorSetup-ABCD-EFGH.exe")
	os.WriteFile(p, []byte("setup"), 0o755)
	return p
}

func TestCodeFromFilename(t *testing.T) {
	for in, want := range map[string]string{
		`C:\Users\u\Downloads\ExcelTallyConnectorSetup-ABCD-EFGH.exe`:     "ABCD-EFGH",
		`C:\Users\u\Downloads\ExcelTallyConnectorSetup-abcd-efgh (1).exe`: "ABCD-EFGH",
		`ExcelTallyConnectorSetup_WXYZ2345.exe`:                           "WXYZ-2345",
		`ExcelTallyConnectorSetup.exe`:                                    "",
		`ExcelTallyConnectorSetup-ABCD-EFGHX.exe`:                         "",
		`ExcelTallyConnectorSetup-AB0D-EFGH.exe`:                          "", // 0 is not in the code alphabet
	} {
		if got := CodeFromFilename(in); got != want {
			t.Errorf("CodeFromFilename(%q)=%q want %q", in, got, want)
		}
	}
}

func TestPlan(t *testing.T) {
	cases := []struct {
		in   Installed
		want Action
	}{
		{Installed{}, Fresh}, {Installed{true, "1.2.0"}, Repair}, {Installed{true, "1.1.0"}, Upgrade}, {Installed{true, "1.3.0"}, Downgrade},
	}
	for _, c := range cases {
		if got := Plan(c.in, "1.2.0"); got != c.want {
			t.Errorf("Plan(%+v)=%v want %v", c.in, got, c.want)
		}
	}
}

func TestFreshInstallUpgradeRepairUninstall(t *testing.T) {
	l, reg, ag := Layout{LocalAppData: t.TempDir()}, fakeReg{}, &fakeAgent{}
	setup := setupFile(t)

	// fresh
	if err := Install(l, reg, ag.hooks(), []byte("agent v1.1.0"), setup, "1.1.0"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(l.AgentPath()); string(b) != "agent v1.1.0" {
		t.Fatalf("agent: %q", b)
	}
	if b, _ := os.ReadFile(l.SetupPath()); string(b) != "setup" {
		t.Fatal("setup copy missing")
	}
	if v, _ := reg.GetString(RunKey, RunValue); v != `"`+l.AgentPath()+`" background` {
		t.Fatalf("run key: %q", v)
	}
	if v, _ := reg.GetString(UninstallKey, "UninstallString"); v != `"`+l.SetupPath()+`" /uninstall` {
		t.Fatalf("uninstall string: %q", v)
	}
	if in := Detect(l, reg); !in.Present || in.Version != "1.1.0" || ag.running != 1 {
		t.Fatalf("after install: %+v running=%d", in, ag.running)
	}
	// the pairing and journal in the data folder survive upgrades
	os.WriteFile(filepath.Join(l.DataDir(), "credential.bin"), []byte("secret"), 0o600)

	// upgrade: the running agent is stopped, replaced and started again; data kept
	if Plan(Detect(l, reg), "1.2.0") != Upgrade {
		t.Fatal("expected upgrade")
	}
	if err := Install(l, reg, ag.hooks(), []byte("agent v1.2.0"), setup, "1.2.0"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(l.AgentPath()); string(b) != "agent v1.2.0" || ag.stops != 2 || ag.starts != 2 {
		t.Fatalf("upgrade: %q stops=%d starts=%d", b, ag.stops, ag.starts)
	}
	if b, _ := os.ReadFile(filepath.Join(l.DataDir(), "credential.bin")); string(b) != "secret" {
		t.Fatal("upgrade lost the pairing")
	}
	if _, err := os.Stat(l.AgentPath() + ".old"); !os.IsNotExist(err) {
		t.Fatal("previous version left behind")
	}
	if v, _ := reg.GetString(UninstallKey, "DisplayVersion"); v != "1.2.0" {
		t.Fatalf("version: %q", v)
	}

	// repair from the installed setup copy (it does not copy itself onto itself)
	os.Remove(l.AgentPath())
	if err := Install(l, reg, ag.hooks(), []byte("agent v1.2.0"), l.SetupPath(), "1.2.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(l.AgentPath()); err != nil {
		t.Fatal("repair did not restore the agent")
	}

	// uninstall
	if err := Uninstall(l, reg, ag.hooks()); err != nil {
		t.Fatal(err)
	}
	if len(reg) != 0 {
		t.Fatalf("registry left: %v", reg)
	}
	if _, err := os.Stat(l.DataDir()); !os.IsNotExist(err) {
		t.Fatal("data (credential) left behind")
	}
	if _, err := os.Stat(l.AgentPath()); !os.IsNotExist(err) {
		t.Fatal("agent left behind")
	}
	if ag.running != 0 {
		t.Fatal("agent still running")
	}
	if left := Leftovers(l, reg); len(left) != 0 {
		t.Fatalf("leftovers after uninstall: %v", left)
	}
	// reinstall after uninstall is a fresh install
	if Plan(Detect(l, reg), "1.2.0") != Fresh {
		t.Fatal("reinstall should be fresh")
	}
	if err := Install(l, reg, ag.hooks(), []byte("agent v1.2.0"), setup, "1.2.0"); err != nil {
		t.Fatal(err)
	}
}

func TestFailedFreshInstallIsUndone(t *testing.T) {
	l, reg := Layout{LocalAppData: t.TempDir()}, fakeReg{}
	h := Hooks{StopAgent: func(string) bool { return true }, StartAgent: func(string) error { return errors.New("blocked by policy") }}
	err := Install(l, reg, h, []byte("agent"), setupFile(t), "1.2.0")
	if err == nil || !strings.Contains(err.Error(), "could not be started") {
		t.Fatalf("err = %v", err)
	}
	if len(reg) != 0 {
		t.Fatalf("registry not rolled back: %v", reg)
	}
	if _, err := os.Stat(l.InstallDir()); !os.IsNotExist(err) {
		t.Fatal("files not rolled back")
	}
}

func TestFailedUpgradeRestoresPreviousVersion(t *testing.T) {
	l, reg, ag := Layout{LocalAppData: t.TempDir()}, fakeReg{}, &fakeAgent{}
	if err := Install(l, reg, ag.hooks(), []byte("agent v1.1.0"), setupFile(t), "1.1.0"); err != nil {
		t.Fatal(err)
	}
	h := ag.hooks()
	h.StartAgent = func(string) error { return errors.New("blocked") }
	if err := Install(l, reg, h, []byte("agent v1.2.0"), setupFile(t), "1.2.0"); err == nil {
		t.Fatal("expected failure")
	}
	if b, _ := os.ReadFile(l.AgentPath()); string(b) != "agent v1.1.0" {
		t.Fatalf("previous agent not restored: %q", b)
	}
	if v, _ := reg.GetString(RunKey, RunValue); v == "" {
		t.Fatal("an upgrade failure must not remove automatic start")
	}
}

func TestAgentThatWillNotStopBlocksInstall(t *testing.T) {
	l, reg := Layout{LocalAppData: t.TempDir()}, fakeReg{}
	h := Hooks{StopAgent: func(string) bool { return false }, StartAgent: func(string) error { return nil }}
	if err := Install(l, reg, h, []byte("agent"), setupFile(t), "1.2.0"); err == nil {
		t.Fatal("expected refusal")
	}
	if err := Install(l, reg, Hooks{StopAgent: func(string) bool { return true }, StartAgent: func(string) error { return nil }}, nil, "", "1.2.0"); err == nil {
		t.Fatal("a setup without the agent must refuse")
	}
}

func TestLeftoversWhenTheAgentCannotBeStopped(t *testing.T) {
	l, reg, ag := Layout{LocalAppData: t.TempDir()}, fakeReg{}, &fakeAgent{}
	if err := Install(l, reg, ag.hooks(), []byte("agent"), setupFile(t), "1.3.0"); err != nil {
		t.Fatal(err)
	}
	if left := Leftovers(l, reg); len(left) != 4 { // run value, apps entry, agent, data dir
		t.Fatalf("installed: %v", left)
	}
	stuck := Hooks{StopAgent: func(string) bool { return false }, StartAgent: func(string) error { return nil }}
	if err := Uninstall(l, reg, stuck); err == nil {
		t.Fatal("uninstall must fail when the agent keeps running")
	}
	if left := Leftovers(l, reg); len(left) == 0 {
		t.Fatal("nothing reported left although nothing was removed")
	}
}

// An install made by 1.3.x (agent file tally-agent.exe) is upgraded in place: both file names are stopped, the new
// ExcelTallyConnector.exe is installed and the old file is removed; uninstall then leaves nothing of this project.
// Another project's connector (inven-logic's TallySync: its own folders and registry entries) is never touched.
func TestUpgradeFromLegacyAgentNameAndIsolationFromOtherConnectors(t *testing.T) {
	local := t.TempDir()
	l := Layout{LocalAppData: local}
	reg := fakeReg{}
	os.MkdirAll(l.InstallDir(), 0o755)
	os.WriteFile(l.LegacyAgentPath(), []byte("old agent"), 0o755)
	reg.SetString(UninstallKey, "DisplayVersion", "1.3.0")
	reg.SetString(RunKey, RunValue, `"`+l.LegacyAgentPath()+`" background`)

	// another project's connector beside this one
	other := []string{
		filepath.Join(local, "Programs", "TallyConnector", "tallysync.exe"),
		filepath.Join(local, "TallyConnector", "tallysync.conf"),
		filepath.Join(local, "Programs", "ExcelTallyConnectorBeta", "agent.exe"), // a name that merely starts the same
	}
	for _, p := range other {
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("other project"), 0o644)
	}
	otherRun, otherUninstall := `"C:\Program Files\TallyConnector\tallysync.exe"`, `Software\Microsoft\Windows\CurrentVersion\Uninstall\TallyConnector`
	reg.SetString(RunKey, "TallySync", otherRun)
	reg.SetString(otherUninstall, "DisplayName", "Tally Connector")

	if in := Detect(l, reg); !in.Present || in.Version != "1.3.0" {
		t.Fatalf("a 1.3.x install must be detected: %+v", in)
	}
	var stopped []string
	h := Hooks{StopAgent: func(p string) bool { stopped = append(stopped, p); return true }, StartAgent: func(string) error { return nil }}
	if err := Install(l, reg, h, []byte("new agent"), setupFile(t), "1.4.0"); err != nil {
		t.Fatal(err)
	}
	if len(stopped) != 2 || stopped[0] != l.AgentPath() || stopped[1] != l.LegacyAgentPath() {
		t.Fatalf("only this install's own agent paths may be stopped: %v", stopped)
	}
	if exists(l.LegacyAgentPath()) || !exists(l.AgentPath()) {
		t.Fatal("the old agent file must be replaced by ExcelTallyConnector.exe")
	}
	if v, _ := reg.GetString(RunKey, RunValue); v != l.RunCommand() || !strings.Contains(v, "ExcelTallyConnector.exe") {
		t.Fatalf("sign-in entry not moved to the new file: %q", v)
	}

	if err := Uninstall(l, reg, h); err != nil {
		t.Fatal(err)
	}
	if left := Leftovers(l, reg); len(left) != 0 {
		t.Fatalf("leftovers: %v", left)
	}
	for _, p := range other {
		if b, err := os.ReadFile(p); err != nil || string(b) != "other project" {
			t.Fatalf("another project's file was touched: %s", p)
		}
	}
	if v, _ := reg.GetString(RunKey, "TallySync"); v != otherRun {
		t.Fatal("another project's sign-in entry was touched")
	}
	if v, _ := reg.GetString(otherUninstall, "DisplayName"); v != "Tally Connector" {
		t.Fatal("another project's Installed apps entry was touched")
	}
}
