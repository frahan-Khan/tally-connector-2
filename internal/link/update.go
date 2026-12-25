package link

import (
	"context"
	"regexp"
	"strings"
)

// UpdateOffer is the server's "update" message: a newer agent setup, served by the same server this agent is paired
// with (Path is a path on that server, never another host), and the SHA-256 the download must have.
type UpdateOffer struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	Path    string `json:"path"`
}

var (
	versionRe = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	shaRe     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	pathRe    = regexp.MustCompile(`^/agent-api/[A-Za-z0-9/._-]+$`)
)

// Valid is whether the offer is well formed: a plain version, a hex SHA-256 and a path on the agent API.
func (o UpdateOffer) Valid() bool {
	return versionRe.MatchString(o.Version) && shaRe.MatchString(o.SHA256) && pathRe.MatchString(o.Path) && !strings.Contains(o.Path, "..")
}

// Busy is whether a TallyPrime request is in flight: no update starts then.
func (a *Agent) Busy() bool { return a.sem != nil && len(a.sem) > 0 }

func (a *Agent) update(ctx context.Context, c *conn, offer UpdateOffer) {
	report := func(state, detail string) {
		_ = c.send(ctx, map[string]any{"type": "update-status", "version": offer.Version, "state": state, "detail": detail})
	}
	switch {
	case !offer.Valid():
		report("failed", "The update offer was not valid.")
	case a.OnUpdate == nil:
		report("unsupported", "This installation cannot update itself. Download and run the new setup on this PC.")
	case !NewerVersion(offer.Version, a.Version):
		report("current", "This agent is already up to date.")
	case a.Busy():
		report("busy", "An import is in progress on this PC. The update will be offered again when it has finished.")
	case !a.updating.CompareAndSwap(false, true):
		report("busy", "An update is already being installed.")
	default:
		defer a.updating.Store(false)
		a.OnUpdate(ctx, offer, report)
	}
}

// NewerVersion is whether version a (x.y.z) is newer than b. Anything unparsable counts as 0.0.0.
func NewerVersion(a, b string) bool {
	pa, pb := parseVersion(a), parseVersion(b)
	for i := range pa {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

func parseVersion(v string) [3]int {
	var out [3]int
	if !versionRe.MatchString(v) {
		return out
	}
	n, part := 0, 0
	for _, ch := range v + "." {
		if ch == '.' {
			out[part] = n
			n, part = 0, part+1
			continue
		}
		n = n*10 + int(ch-'0')
	}
	return out
}
