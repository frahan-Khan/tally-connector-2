//go:build !windows

package discovery

const Supported = false

// Discover on non-Windows systems cannot inspect processes; it returns the configured ports without listener details.
func Discover(extra []int, includeTally bool) ([]Endpoint, error) {
	var out []Endpoint
	for _, p := range extra {
		out = append(out, Endpoint{Port: p})
	}
	return out, nil
}
