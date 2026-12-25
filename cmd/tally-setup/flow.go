//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"tallyconnector2/internal/config"
	"tallyconnector2/internal/pairing"
	"tallyconnector2/internal/setup"
	"tallyconnector2/internal/winutil"
)

// agentState is what the running agent writes to state.json (see cmd/tally-agent/background.go).
type agentState struct {
	Connected bool      `json:"connected"`
	Status    string    `json:"status"`
	Instances int       `json:"instances"`
	Companies []string  `json:"companies"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func readState() agentState {
	var s agentState
	b, err := os.ReadFile(filepath.Join(config.Dir(), "state.json"))
	if err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func host(server string) string {
	if u, err := url.Parse(server); err == nil && u.Host != "" {
		return u.Host
	}
	return server
}

// pairingState is what is known about this PC's pairing before the setup runs.
func pairingState() (cfg config.Config, paired bool) {
	cfg, _ = config.Load()
	_, err := config.LoadSecret()
	return cfg, cfg.AgentID != "" && err == nil
}

func pickServer(o options, cfg config.Config, paired bool, code string) string {
	switch {
	case o.server != "":
		return o.server
	case paired && code == "" && cfg.Server != "":
		return cfg.Server
	case defaultServer != "":
		return defaultServer
	default:
		return cfg.Server
	}
}

func wizard(w *window, o options, l setup.Layout, self string) {
	reg := setup.CurrentUser{}
	code := pairing.NormalizeCode(o.code)
	if code == "" {
		code = setup.CodeFromFilename(self)
	}
	cfg, paired := pairingState()
	server := pickServer(o, cfg, paired, code)
	in := setup.Detect(l, reg)
	act := setup.Plan(in, version)

	if setup.LegacyServiceInstalled() && !removeLegacy(w) {
		return
	}
	if act == setup.Downgrade {
		w.ask(view{Title: "A newer version is already installed", Body: fmt.Sprintf("Version %s of the connector is installed on this PC, which is newer than this setup (%s). Nothing needs to be done.", in.Version, version), Primary: "Close"})
		return
	}

	title, verb := "Install the Excel to Tally Connector", "Install"
	body := "The connector lets the Excel importer website send your transactions to TallyPrime on this PC.\n\n" +
		"It is installed for your Windows account only (no administrator rights needed) and starts automatically when you sign in."
	switch act {
	case setup.Upgrade:
		title, verb = "Update the Excel to Tally Connector", "Update"
		body = fmt.Sprintf("Version %s is installed. This updates it to version %s.\n\nYour connection to the website is kept.", in.Version, version)
	case setup.Repair:
		title, verb = "Repair the Excel to Tally Connector", "Repair"
		body = "This reinstalls the connector and starts it again. Your connection to the website is kept."
	}
	status, danger := "", false
	needCode := code == "" && !paired
	wasPaired := paired
	for {
		v := view{Title: title, Body: body, Primary: verb, Second: "Cancel", Status: status, Danger: danger}
		if server != "" {
			v.Body += "\n\nWebsite: " + host(server)
		}
		if needCode {
			v.CodeLabel, v.Code, v.FocusCode = "Pairing code shown on the website:", code, true
		}
		if server == "" || danger && strings.Contains(status, "website address") {
			v.ServerLabel, v.Server = "Website address (for example https://importer.example.com):", server
		}
		ev := w.ask(v)
		if ev.button != 1 {
			return
		}
		if needCode {
			if code = pairing.NormalizeCode(ev.code); code == "" {
				status, danger = "Type the 8-character code shown on the website, for example ABCD-EFGH.", true
				continue
			}
		}
		if v.ServerLabel != "" {
			server = strings.TrimSpace(ev.server)
		}
		if _, err := config.HTTPBase(server, false); err != nil {
			status, danger = "Check the website address: it must start with https://.", true
			continue
		}

		// 1. pair (before touching any file, so a wrong or expired code changes nothing)
		verify := cfg.VerifyCode
		if code != "" {
			w.show(view{Title: "Connecting to the website…", Body: "Pairing this PC with your account on " + host(server) + ".", Progress: true})
			r, err := pairing.Pair(context.Background(), server, code, "", version, false)
			var pe *pairing.Error
			switch {
			case errors.As(err, &pe) && pe.Expired() && wasPaired && !needCode:
				// an old download re-run on a PC that is already paired: keep the existing pairing
				logLine("pairing code from the file name was already used; keeping the existing pairing")
				code = ""
			case errors.As(err, &pe) && pe.Expired():
				code, needCode = "", true
				status, danger = "That code has expired or was already used. On the website, click \"Get a new code\" and type the new code here.", true
				continue
			case errors.As(err, &pe):
				status, danger = pe.Message, true
				continue
			case err != nil:
				logLine("pairing: " + err.Error())
				status, danger = "Could not reach "+host(server)+". Check the internet connection (or ask your IT team whether a firewall blocks it), then try again.", true
				continue
			}
			if err == nil {
				verify, paired = r.VerifyCode, true
			}
		}

		// 2. install and start
		w.show(view{Title: "Installing…", Body: "Copying the connector to your account, registering it to start when you sign in, and starting it.", Progress: true})
		_ = os.Remove(filepath.Join(l.DataDir(), "state.json")) // fresh state from the agent about to start
		if err := setup.Install(l, reg, setup.WindowsHooks(), embeddedAgent, self, version); err != nil {
			logLine("install: " + err.Error())
			title, verb, body = "The installation did not finish", "Try again", friendlyInstallError(err)
			status, danger, needCode, code = "", false, false, ""
			continue
		}
		if !paired {
			w.ask(view{Title: "Installed", Body: "The connector is installed and running, but this PC is not paired with a website yet.\n\nOpen the Excel importer website, click Connect TallyPrime and download the connector from there.", Primary: "Finish"})
			return
		}
		approve(w, server, verify)
		return
	}
}

// approve shows the confirmation code until the website approves this PC, then what TallyPrime the agent found.
func approve(w *window, server, verify string) {
	start := time.Now()
	for {
		st := readState()
		if st.Status == "APPROVED" {
			break
		}
		v := view{Title: "Approve this PC on the website", Second: "Close", Progress: true}
		switch {
		case st.Status == "REJECTED":
			w.ask(view{Title: "This PC was removed on the website", Body: "The website no longer accepts this PC (it was removed under Devices). Download the connector again from the website's Connect TallyPrime page to connect it.", Primary: "Close"})
			return
		case st.Status == "PENDING" || st.Connected:
			v.Body = "Go back to the website and type this confirmation code. It proves that this PC is yours; nothing can be imported until you do."
			v.Big = verify
			v.Status = "Waiting for approval…"
		default:
			v.Body = "Starting the connector and connecting to " + host(server) + "…"
			if time.Since(start) > 25*time.Second {
				v.Status = "Still connecting. If this continues, check the internet connection or ask your IT team whether a firewall blocks " + host(server) + "."
			}
		}
		if waitOrClose(w, v, time.Second) {
			w.ask(view{Title: "You can approve later", Body: "The connector keeps running. Open the website's Connect TallyPrime page and type the confirmation code shown there for this PC:\n\n" + verify, Primary: "Finish"})
			return
		}
	}
	// TallyPrime companies
	deadline := time.Now().Add(20 * time.Second)
	var st agentState
	for time.Now().Before(deadline) {
		if st = readState(); st.Instances > 0 && len(st.Companies) > 0 {
			break
		}
		if waitOrClose(w, view{Title: "Approved", Body: "Looking for TallyPrime on this PC…", Progress: true, Second: "Skip"}, time.Second) {
			break
		}
	}
	body := "This PC is connected. "
	switch {
	case len(st.Companies) > 0:
		body += "TallyPrime is open with: " + strings.Join(st.Companies, ", ") + ".\n\nReturn to the website and choose the company to import into."
	case setup.TallyPrimeOpen():
		body += "TallyPrime is open but does not accept connections yet. In TallyPrime press F1 (Help) > Settings > Connectivity, set \"TallyPrime acts as\" to Both, and restart TallyPrime. The connector finds it automatically."
	default:
		body += "Open TallyPrime with your company: the connector finds it automatically, and the website lists it within a minute."
	}
	w.ask(view{Title: "All set", Body: body + "\n\nThe connector starts by itself whenever you sign in to Windows.", Primary: "Finish"})
}

// waitOrClose shows v for d; true when the user pressed its secondary button or closed the window.
func waitOrClose(w *window, v view, d time.Duration) bool {
	v.CanClose = true
	w.show(v)
	select {
	case ev := <-w.events:
		return ev.button != 1
	case <-time.After(d):
		return false
	}
}

func friendlyInstallError(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "could not be stopped"):
		return "The connector that is already running could not be stopped. Restart Windows and run this setup again."
	case strings.Contains(msg, "could not be started"):
		return "The connector was copied but Windows did not let it start. Antivirus or company policy may have blocked it: ask your IT team to allow \"Excel to Tally Connector\", then try again.\n\nDetails were written to " + os.TempDir() + `\ExcelTallyConnectorSetup.log.`
	case strings.Contains(msg, "does not contain the agent"):
		return "This setup file is incomplete. Download it again from the website."
	default:
		return "Something went wrong while installing. Nothing was left half-installed. Try again, or restart Windows first.\n\nDetails were written to " + os.TempDir() + `\ExcelTallyConnectorSetup.log.`
	}
}

// removeLegacy offers to remove a service install made earlier with the command line; Windows asks for permission.
func removeLegacy(w *window) bool {
	ev := w.ask(view{Title: "An older connector must be removed first",
		Body:    "An earlier version of the connector is installed on this PC as a Windows service. It has to be removed before this version is installed.\n\nWindows will ask for your permission. Afterwards, remove the old PC under Devices on the website.",
		Primary: "Remove it", Second: "Cancel"})
	if ev.button != 1 {
		return false
	}
	w.show(view{Title: "Removing the older connector…", Progress: true})
	self, _ := os.Executable()
	if err := runElevated(self, "/remove-legacy-service"); err != nil || setup.LegacyServiceInstalled() {
		w.ask(view{Title: "The older connector was not removed", Body: "Windows' permission was not given, or the removal failed. Run this setup again and allow it, or ask your IT team to remove the \"Excel to Tally Connector\" (ExcelTallyConnector or TallyConnector2Agent) service.", Primary: "Close"})
		return false
	}
	return true
}

func quietInstall(o options, l setup.Layout, self string) error {
	reg := setup.CurrentUser{}
	in := setup.Detect(l, reg)
	if o.update && !in.Present {
		return errors.New("update: the connector is not installed")
	}
	if setup.Plan(in, version) == setup.Downgrade {
		logLine("newer version " + in.Version + " already installed; nothing done")
		return nil
	}
	if setup.LegacyServiceInstalled() {
		return errors.New("an older service install must be removed first (run the setup without /quiet)")
	}
	code := pairing.NormalizeCode(o.code)
	fromName := false
	if code == "" {
		code, fromName = setup.CodeFromFilename(self), true
	}
	if code != "" {
		cfg, paired := pairingState()
		server := pickServer(o, cfg, paired, code)
		if _, err := pairing.Pair(context.Background(), server, code, "", version, false); err != nil {
			var pe *pairing.Error
			if !(fromName && paired && errors.As(err, &pe) && pe.Expired()) {
				return fmt.Errorf("pairing: %w", err)
			}
			logLine("pairing code from the file name was already used; keeping the existing pairing")
		}
	}
	_ = os.Remove(filepath.Join(l.DataDir(), "state.json"))
	if err := setup.Install(l, reg, setup.WindowsHooks(), embeddedAgent, self, version); err != nil {
		return err
	}
	logLine(fmt.Sprintf("installed %s (was %q)", version, in.Version))
	return nil
}

func uninstall(o options, l setup.Layout, self string) error {
	// The installed setup copy cannot delete itself while it runs: it continues from a temporary copy.
	if !o.fromTemp && strings.EqualFold(filepath.Clean(self), filepath.Clean(l.SetupPath())) {
		tmp := filepath.Join(os.TempDir(), fmt.Sprintf("ExcelTallyConnectorUninstall-%d.exe", os.Getpid()))
		b, err := os.ReadFile(self)
		if err == nil {
			err = os.WriteFile(tmp, b, 0o755)
		}
		if err == nil {
			args := append([]string{"/uninstall", "/fromtemp"}, quietArg(o)...)
			if o.removal != "" {
				args = append(args, "/removal", o.removal)
			}
			cmd := exec.Command(tmp, args...)
			cmd.Dir = os.TempDir() // not the install folder, which it is about to delete
			cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
			if err = cmd.Start(); err == nil {
				return nil
			}
		}
	}
	removed := false
	if o.fromTemp {
		// started with the install folder as working directory, which would keep that folder from being deleted
		_ = os.Chdir(os.TempDir())
		defer func() { deleteLater(self, l.InstallDir(), removed) }()
	}
	if !o.quiet && messageBox(setup.ProductName, "Remove the Excel to Tally Connector from this PC?\n\nImports from the website to TallyPrime on this PC will stop.", 0x24) != 6 {
		return nil
	}
	// Removal requested by the website (and confirmed at this PC): read how to report the result before the
	// uninstall deletes the credential.
	var rep *removalReport
	if o.removal != "" {
		var err error
		if rep, err = newRemovalReport(o.removal); err != nil {
			logLine("removal: cannot report the result: " + err.Error())
		}
	}
	reg := setup.CurrentUser{}
	uerr := setup.Uninstall(l, reg, setup.WindowsHooks())
	for i := 0; i < 50; i++ { // the copy in the install folder is free once the process that started us exits
		if os.Remove(l.SetupPath()) == nil || isNotExist(l.SetupPath()) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	_ = os.Remove(l.InstallDir())
	cleanOldUninstallCopies(self)

	// success only when nothing of the install is left and no connector process runs
	left := setup.Leftovers(l, reg)
	if !isNotExist(l.SetupPath()) {
		left = append(left, l.SetupPath())
	}
	if winutil.Running() {
		left = append(left, "the running connector")
	}
	problem := ""
	switch {
	case uerr != nil && len(left) > 0:
		problem = uerr.Error() + ". Still present: " + strings.Join(left, ", ")
	case uerr != nil:
		problem = uerr.Error()
	case len(left) > 0:
		problem = "still present: " + strings.Join(left, ", ")
	}
	if problem != "" {
		logLine("uninstall incomplete: " + problem)
	} else {
		logLine("uninstalled")
		removed = true
	}
	if rep != nil {
		if err := rep.send(problem); err != nil {
			logLine("removal: could not report the result to the website: " + err.Error())
		}
	}
	if problem != "" {
		return errors.New("The connector was not completely removed: " + problem + "\n\nRestart Windows and run the uninstall again from Settings → Apps → Installed apps.")
	}
	if !o.quiet {
		messageBox(setup.ProductName, "The connector was removed.\n\nAlso remove this PC under Devices on the website.", 0x40)
	}
	return nil
}

// removalReport tells the website the verified outcome of its removal request, with this device's credential.
type removalReport struct {
	url, auth, id string
}

func newRemovalReport(id string) (*removalReport, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	secret, err := config.LoadSecret()
	if err != nil {
		return nil, err
	}
	base, err := config.HTTPBase(cfg.Server, cfg.AllowInsecure)
	if err != nil {
		return nil, err
	}
	return &removalReport{url: base + "/agent-api/removed", auth: "Bearer " + cfg.AgentID + "." + secret, id: id}, nil
}

func (r *removalReport) send(problem string) error {
	body, _ := json.Marshal(map[string]any{"removalId": r.id, "ok": problem == "", "detail": truncate(problem, 480)})
	var last error
	for attempt := 0; attempt < 4; attempt++ {
		if attempt > 0 {
			time.Sleep(3 * time.Second)
		}
		req, _ := http.NewRequest(http.MethodPost, r.url, bytes.NewReader(body))
		req.Header.Set("Authorization", r.auth)
		req.Header.Set("Content-Type", "application/json")
		res, err := (&http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}).Do(req)
		if err != nil {
			last = err
			continue
		}
		res.Body.Close()
		if res.StatusCode < 300 {
			return nil
		}
		last = fmt.Errorf("HTTP %d", res.StatusCode)
		if res.StatusCode < 500 {
			return last // refused (unknown removal or revoked device): retrying does not help
		}
	}
	return last
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// deleteLater removes this temporary uninstaller copy a few seconds after it exits (a running exe cannot delete
// itself), then the install folder if it is empty (rmdir without /s never deletes contents). After a complete
// removal it also deletes this setup's own log. Only our own copies in %TEMP%, our own install folder and our own
// log are ever named.
func deleteLater(self, installDir string, removed bool) {
	if !isOwnTempCopy(self) || strings.ContainsAny(self+installDir, `"%&|<>^`) {
		return
	}
	line := `cmd.exe /d /c ping -n 4 127.0.0.1 >nul & del /f /q "` + self + `"`
	if strings.EqualFold(filepath.Base(installDir), config.ProductDir) {
		line += ` & rmdir "` + installDir + `"`
	}
	if removed {
		line += ` & del /f /q "` + filepath.Join(os.TempDir(), "ExcelTallyConnectorSetup.log") + `"`
	}
	cmd := exec.Command("cmd.exe")
	cmd.Dir = os.TempDir()
	// the command line is passed as is: Go's argument quoting (\") is not understood by cmd.exe
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line, HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP}
	_ = cmd.Start()
}

// cleanOldUninstallCopies removes temporary uninstaller copies left by earlier runs.
func cleanOldUninstallCopies(self string) {
	old, _ := filepath.Glob(filepath.Join(os.TempDir(), "ExcelTallyConnectorUninstall-*.exe"))
	for _, p := range old {
		if !strings.EqualFold(p, self) && isOwnTempCopy(p) {
			_ = os.Remove(p)
		}
	}
}

func isOwnTempCopy(p string) bool {
	name := filepath.Base(p)
	return strings.EqualFold(filepath.Clean(filepath.Dir(p)), filepath.Clean(os.TempDir())) &&
		strings.HasPrefix(strings.ToLower(name), "exceltallyconnectoruninstall-") && strings.HasSuffix(strings.ToLower(name), ".exe")
}

func quietArg(o options) []string {
	if o.quiet {
		return []string{"/quiet"}
	}
	return nil
}

func isNotExist(p string) bool {
	_, err := os.Stat(p)
	return os.IsNotExist(err)
}
