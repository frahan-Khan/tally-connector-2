package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"tallyconnector2/internal/config"
	"tallyconnector2/internal/link"
	"tallyconnector2/internal/winutil"
)

const maxSetupSize = 200 << 20

// selfUpdate installs an update offered by the server this PC is paired with: it downloads the setup from that same
// server (never another host), checks the SHA-256 the server announced over the authenticated link, checks the
// Authenticode signature whenever this agent itself is signed, and runs the setup in update mode. The setup stops
// this agent, replaces it, and starts the new one; nothing else on the PC changes and no administrator rights are used.
func selfUpdate(cfg config.Config, log *slog.Logger) func(context.Context, link.UpdateOffer, func(string, string)) {
	return func(ctx context.Context, o link.UpdateOffer, report func(string, string)) {
		fail := func(msg string, err error) {
			log.Error("update failed", "version", o.Version, "step", msg, "err", err)
			currentState().set(func(s *agentState) { s.Update = "failed" })
			report("failed", msg)
		}
		base, err := config.HTTPBase(cfg.Server, cfg.AllowInsecure)
		if err != nil {
			fail("The server address is not valid.", err)
			return
		}
		report("downloading", "")
		currentState().set(func(s *agentState) { s.Update = "downloading " + o.Version })
		dir := filepath.Join(config.Dir(), "updates")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			fail("Could not prepare the download folder.", err)
			return
		}
		path := filepath.Join(dir, "ExcelTallyConnectorSetup-"+o.Version+".exe")
		if err := download(ctx, base+o.Path, path, o.SHA256); err != nil {
			fail("The update could not be downloaded safely. It will be offered again.", err)
			return
		}
		self, _ := os.Executable()
		if winutil.VerifySignature(self) == nil { // a signed agent only ever runs a setup that Windows trusts
			report("verifying", "")
			if err := winutil.VerifySignature(path); err != nil {
				_ = os.Remove(path)
				fail("The update's digital signature could not be verified, so it was not installed.", err)
				return
			}
		}
		report("installing", "")
		currentState().set(func(s *agentState) { s.Update = "installing " + o.Version })
		log.Info("installing update", "version", o.Version)
		if err := startDetached(path, "/update", "/quiet"); err != nil {
			fail("The update could not be started.", err)
		}
	}
}

// download fetches url to path, keeping it only if it has the expected SHA-256.
func download(ctx context.Context, url, path, wantSHA string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := (&http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}).Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("server answered %s", res.Status)
	}
	tmp := path + ".part"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(res.Body, maxSetupSize+1))
	f.Close()
	if err == nil && n > maxSetupSize {
		err = fmt.Errorf("download larger than %d bytes", maxSetupSize)
	}
	if err == nil && hex.EncodeToString(h.Sum(nil)) != wantSHA {
		err = fmt.Errorf("SHA-256 mismatch")
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}
