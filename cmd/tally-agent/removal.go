package main

import (
	"errors"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"tallyconnector2/internal/config"
	"tallyconnector2/internal/link"
	"tallyconnector2/internal/winutil"
)

// setupExe is the setup copy the installer keeps next to the agent; it is also the uninstaller.
const setupExe = "ExcelTallyConnectorSetup.exe"

// enableRemoval lets the website's "Remove Connector" work: only after the person at this PC says yes, the installed
// uninstaller runs and reports its verified result to the server with this device's credential.
func enableRemoval(a *link.Agent, cfg config.Config, logger *slog.Logger) {
	host := cfg.Server
	if u, err := url.Parse(cfg.Server); err == nil && u.Host != "" {
		host = u.Host
	}
	a.ConfirmRemoval = func() bool {
		return winutil.ConfirmBox("Excel to Tally Connector",
			"The Excel importer website ("+host+") asks to remove the Excel to Tally Connector from this PC.\n\n"+
				"The connector will stop and be uninstalled. The website will no longer be able to send transactions to TallyPrime on this PC. "+
				"Your Excel files and TallyPrime data are not touched.\n\n"+
				"Remove the connector now?", 2*time.Minute)
	}
	a.StartRemoval = func(removalID string) error {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		setup := filepath.Join(filepath.Dir(exe), setupExe)
		if _, err := os.Stat(setup); err != nil {
			return errors.New("the connector's uninstaller is missing (repair the connector first)")
		}
		logger.Info("starting the uninstaller for the website's removal request")
		return startDetached(setup, "/uninstall", "/quiet", "/removal", removalID)
	}
}
