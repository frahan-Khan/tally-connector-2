//go:build windows

// tally-setup is the one-file Windows setup of the Local Tally Agent for the Excel to TallyPrime importer: a small
// wizard that installs the agent for the signed-in Windows user (no administrator rights), starts it at sign-in,
// pairs it with the website and shows the confirmation code to approve it there.
//
//	ExcelTallyConnectorSetup-ABCD-EFGH.exe    double-clicked: the wizard (the website names the file with a one-time code)
//	... /repair                              the wizard, from Apps & features
//	... /uninstall [/quiet]                   remove it (Apps & features)
//	... /update /quiet                        replace the agent, keep the pairing (run by the agent's self-update)
//	... /install /quiet [/server URL] [/code ABCD-EFGH]   unattended install (IT, tests)
package main

import (
	"fmt"
	"os"
	"strings"

	"tallyconnector2/internal/config"
	"tallyconnector2/internal/setup"
)

// Stamped by scripts/build-setup.ps1 (-ldflags -X): this setup's version and the website its agent connects to.
var (
	version       = "0.0.0-dev"
	defaultServer = ""
)

type options struct {
	install, repair, uninstall, update, quiet, removeLegacy, fromTemp, version bool
	removal                                                                    string // the website's removal request (set by the agent)
	server, code                                                               string
}

func parseArgs(args []string) options {
	var o options
	for i := 0; i < len(args); i++ {
		a := strings.ToLower(strings.TrimLeft(args[i], "/-"))
		next := func() string {
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return ""
		}
		switch a {
		case "install":
			o.install = true
		case "repair":
			o.repair = true
		case "uninstall":
			o.uninstall = true
		case "update":
			o.update = true
		case "quiet", "q", "silent":
			o.quiet = true
		case "remove-legacy-service":
			o.removeLegacy = true
		case "fromtemp":
			o.fromTemp = true
		case "version":
			o.version = true
		case "server":
			o.server = strings.TrimSpace(next())
		case "removal":
			o.removal = next()
		case "code":
			o.code = next()
		}
	}
	return o
}

func main() {
	o := parseArgs(os.Args[1:])
	l := setup.Layout{LocalAppData: os.Getenv("LOCALAPPDATA")}
	if l.LocalAppData == "" {
		fail(o, "Windows did not give this account a local application data folder.")
	}
	config.UsePerUserDir(l.DataDir())
	self, _ := os.Executable()
	var err error
	switch {
	case o.version:
		fmt.Println(version)
		return
	case o.removeLegacy:
		err = setup.RemoveLegacyService()
	case o.uninstall:
		err = uninstall(o, l, self)
	case o.quiet && (o.update || o.install || o.repair):
		err = quietInstall(o, l, self)
	default:
		runWindow(setup.ProductName, func(w *window) { wizard(w, o, l, self) })
	}
	if err != nil {
		fail(o, err.Error())
	}
}

func fail(o options, text string) {
	logLine("error: " + text)
	if !o.quiet && !o.removeLegacy {
		messageBox(setup.ProductName, text, 0x10)
	}
	os.Exit(1)
}

// logLine appends to %TEMP%\ExcelTallyConnectorSetup.log (unattended runs have no window to show errors in).
func logLine(s string) {
	f, err := os.OpenFile(os.TempDir()+`\ExcelTallyConnectorSetup.log`, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s %s\n", version, s)
}
