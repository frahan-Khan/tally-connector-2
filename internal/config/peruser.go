package config

import (
	"os"
	"path/filepath"
	"strings"
)

// This connector's permanent identity. Every folder, registry entry, service, lock and program file it creates is
// named after AppID, so it never shares anything with another project's connector (for example inven-logic's
// TallySync service in %ProgramFiles%\TallyConnector and %ProgramData%\TallyConnector).
const (
	AppID      = "ExcelTallyConnector"
	ProductDir = AppID
	// AgentExe is the installed agent program. LegacyAgentExe is the name this project's own versions up to 1.3.x
	// installed into the same folder; the setup replaces and removes it there, and nowhere else.
	AgentExe       = AppID + ".exe"
	LegacyAgentExe = "tally-agent.exe"
	// ServiceName is the Windows service of a command-line install (tally-agent install-service, administrators only).
	ServiceName = AppID
)

// InstallDir is where the setup puts the agent for this Windows user: %LOCALAPPDATA%\Programs\ExcelTallyConnector.
func InstallDir(localAppData string) string {
	return filepath.Join(localAppData, "Programs", ProductDir)
}

// DataDir is the per-user install's data folder (settings, credential, journal, log): %LOCALAPPDATA%\ExcelTallyConnector.
func DataDir(localAppData string) string {
	return filepath.Join(localAppData, ProductDir)
}

// ServiceDataDir is the data folder of the command-line service install: %ProgramData%\ExcelTallyConnector.
func ServiceDataDir(programData string) string {
	return filepath.Join(programData, ProductDir)
}

// PerUserDataDir is DataDir when this program runs from the per-user install folder, else "".
func PerUserDataDir() string {
	exe, _ := os.Executable()
	return perUserDataDir(exe, os.Getenv("LOCALAPPDATA"))
}

func perUserDataDir(exe, localAppData string) string {
	if exe == "" || localAppData == "" {
		return ""
	}
	if strings.EqualFold(filepath.Clean(filepath.Dir(exe)), filepath.Clean(InstallDir(localAppData))) {
		return DataDir(localAppData)
	}
	return ""
}

// PerUser is whether this agent is the per-user install (its credential is then protected for this Windows user only).
func PerUser() bool {
	if override.dir != "" {
		return override.perUser
	}
	return os.Getenv("TALLY_AGENT_HOME") == "" && PerUserDataDir() != ""
}

var override struct {
	dir     string
	perUser bool
}

// UsePerUserDir makes this process (the setup) read and write the per-user install's data folder dir, so the pairing
// it stores is the one the installed agent uses, protected for this Windows user.
func UsePerUserDir(dir string) { override.dir, override.perUser = dir, true }
