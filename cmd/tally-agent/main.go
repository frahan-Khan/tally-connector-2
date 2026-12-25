// tally-agent is the Local Tally Agent: it runs on the PC with TallyPrime, keeps an outbound encrypted link to the
// Excel to TallyPrime importer, and relays only authorized requests to TallyPrime on this PC. TallyPrime's port is
// never opened to the network.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"tallyconnector2/internal/config"
	"tallyconnector2/internal/journal"
	"tallyconnector2/internal/link"
	"tallyconnector2/internal/pairing"
	"tallyconnector2/internal/tally"
)

var version = "1.4.0"

// attachConsole lets the windows-subsystem build (no window when started at sign-in) print for command-line use.
var attachConsole = func() {}

func main() {
	if isService() {
		runService()
		return
	}
	if len(os.Args) < 2 || os.Args[1] != "background" {
		attachConsole()
	}
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "pair":
		err = pair(os.Args[2:])
	case "background":
		err = background()
	case "run":
		err = runCmd(os.Args[2:])
	case "status":
		err = status()
	case "unpair":
		err = unpair()
	case "install-service":
		err = installService()
	case "uninstall-service":
		err = uninstallService()
	case "version":
		fmt.Println(version)
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `Local Tally Agent `+version+`

  tally-agent pair --server https://importer.example.com --code ABCD-EFGH [--name "Accounts PC"] [--ports 9000,9001] [--no-discover]
  tally-agent background                                 run hidden for this Windows user (started at sign-in by the setup)
  tally-agent run [--ports 9000,9001] [--no-discover]   run in this window (Ctrl+C to stop)
  tally-agent install-service                          run automatically as a Windows service (administrator)
  tally-agent uninstall-service
  tally-agent status                                   pairing state and TallyPrime instances found on this PC
  tally-agent unpair                                   forget this PC's credential
`)
}

func pair(args []string) error {
	fs := flag.NewFlagSet("pair", flag.ExitOnError)
	server := fs.String("server", "", "importer address, e.g. https://importer.example.com")
	code := fs.String("code", "", "pairing code shown in the browser")
	name := fs.String("name", "", "name for this PC (default: computer name)")
	ports := fs.String("ports", "", "TallyPrime ports to always check (default 9000)")
	noDiscover := fs.Bool("no-discover", false, "do not look for tally.exe ports automatically")
	insecure := fs.Bool("allow-insecure", false, "allow plain http to a non-local server (isolated tests only)")
	fs.Parse(args)
	if *server == "" || *code == "" {
		return errors.New("--server and --code are required")
	}
	if _, err := config.HTTPBase(*server, *insecure); err != nil {
		return err
	}
	dev := strings.TrimSpace(*name)
	var err error
	cfgPorts := []int(nil)
	if *ports != "" {
		if cfgPorts, err = parsePorts(*ports); err != nil {
			return err
		}
	}
	r, err := pairing.Pair(context.Background(), *server, *code, dev, version, *insecure)
	if err != nil {
		return fmt.Errorf("pairing failed: %w", err)
	}
	cfg, _ := config.Load()
	if cfgPorts != nil {
		cfg.Ports = cfgPorts
	}
	cfg.Discover = !*noDiscover
	if err := config.Save(cfg); err != nil {
		return err
	}
	dev = r.DeviceName
	fmt.Printf("\nPaired as '%s'.\n\n  Confirmation code:  %s\n\nType this code in the browser (Devices page) to approve this PC. Nothing can be imported until you do.\n"+
		"Then start the agent: 'tally-agent run', or 'tally-agent install-service' to run it automatically.\n", dev, r.VerifyCode)
	return nil
}

func parsePorts(s string) ([]int, error) {
	var out []int
	for _, f := range strings.Split(s, ",") {
		p, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil || p < 1 || p > 65535 {
			return nil, fmt.Errorf("invalid port %q", f)
		}
		out = append(out, p)
	}
	return out, nil
}

// newAgent builds the agent from the saved pairing.
func newAgent(logger *slog.Logger, overridePorts string, noDiscover bool) (*link.Agent, func(), error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, err
	}
	if cfg.AgentID == "" || cfg.Server == "" {
		return nil, nil, errors.New("this PC is not paired: run 'tally-agent pair --server <url> --code <code>' first")
	}
	secret, err := config.LoadSecret()
	if err != nil {
		return nil, nil, err
	}
	url, err := config.SocketURL(cfg.Server, cfg.AllowInsecure)
	if err != nil {
		return nil, nil, err
	}
	if overridePorts != "" {
		if cfg.Ports, err = parsePorts(overridePorts); err != nil {
			return nil, nil, err
		}
	}
	if noDiscover {
		cfg.Discover = false
	}
	dir, err := config.Ensure()
	if err != nil {
		return nil, nil, err
	}
	j, err := journal.Open(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot open the request journal: %w", err)
	}
	a := &link.Agent{URL: url, AgentID: cfg.AgentID, Secret: secret, Version: version, Ports: cfg.Ports, Discover: cfg.Discover,
		Tally: tally.NewClient(), Journal: j, Log: logger}
	observe(a, logger, cfg.VerifyCode)
	if config.PerUser() {
		a.OnUpdate = selfUpdate(cfg, logger)
		enableRemoval(a, cfg, logger)
	}
	return a, func() { j.Close() }, nil
}

func logger(alsoStdout bool) (*slog.Logger, func()) {
	dir, err := config.Ensure()
	var w io.Writer = os.Stdout
	closeFn := func() {}
	if err == nil {
		path := filepath.Join(dir, "agent.log")
		if st, e := os.Stat(path); e == nil && st.Size() > 10<<20 {
			_ = os.Rename(path, path+".1")
		}
		if f, e := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); e == nil {
			closeFn = func() { f.Close() }
			if alsoStdout {
				w = io.MultiWriter(os.Stdout, f)
			} else {
				w = f
			}
		}
	}
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo})), closeFn
}

func runCmd(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	ports := fs.String("ports", "", "TallyPrime ports to check (overrides the saved list)")
	noDiscover := fs.Bool("no-discover", false, "do not look for tally.exe ports automatically")
	fs.Parse(args)
	log, closeLog := logger(true)
	defer closeLog()
	a, closeAgent, err := newAgent(log, *ports, *noDiscover)
	if err != nil {
		return err
	}
	defer closeAgent()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return a.Run(ctx)
}

func status() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	fmt.Println("Data folder:", config.Dir())
	if cfg.AgentID == "" {
		fmt.Println("Not paired.")
	} else {
		_, serr := config.LoadSecret()
		fmt.Printf("Server: %s\nDevice: %s (%s)\nCredential stored: %v\n", cfg.Server, cfg.DeviceName, cfg.AgentID, serr == nil)
		if cfg.VerifyCode != "" {
			fmt.Println("Confirmation code (for approval in the browser):", cfg.VerifyCode)
		}
	}
	fmt.Printf("Ports: %v, automatic discovery: %v\n\n", cfg.Ports, cfg.Discover)
	a := &link.Agent{Ports: cfg.Ports, Discover: cfg.Discover, Tally: tally.NewClient(), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, in := range a.Inventory(ctx) {
		state := "not answering"
		switch {
		case in.Ambiguous:
			state = "AMBIGUOUS"
		case in.Connected:
			state = fmt.Sprintf("%d compan(ies) open", len(in.Companies))
		}
		fmt.Printf("  port %d: %s %s\n", in.Port, state, in.Message)
		for _, c := range in.Companies {
			fmt.Printf("      - %s (GUID %s)\n", c.Name, c.GUID)
		}
	}
	return nil
}

func unpair() error {
	if err := config.Forget(); err != nil {
		return err
	}
	cfg, _ := config.Load()
	cfg.AgentID, cfg.VerifyCode = "", ""
	if err := config.Save(cfg); err != nil {
		return err
	}
	fmt.Println("This PC's credential was deleted. Also revoke the device in the browser (Devices page).")
	return nil
}
