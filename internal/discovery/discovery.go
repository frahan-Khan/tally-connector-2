// Package discovery finds TallyPrime instances on this PC: tally.exe processes and the TCP ports they listen on.
package discovery

// Process is one tally.exe (or other process) listening on a port.
type Process struct {
	PID        int    `json:"pid"`
	Executable string `json:"executable"`
	StartedAt  string `json:"startedAt"`
}

// Endpoint is a local TCP port with everything listening on it. More than one listener makes it ambiguous: a
// request could reach either, so the agent refuses to use it.
type Endpoint struct {
	Port      int
	Listeners []Process // all processes listening on the port
	Tally     []Process // the tally.exe ones among them
}

func (e Endpoint) Ambiguous() bool { return len(e.Listeners) > 1 }
