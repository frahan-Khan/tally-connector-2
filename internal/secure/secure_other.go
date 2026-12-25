//go:build !windows

package secure

import "errors"

const Supported = false

// Without DPAPI the credential is stored as-is in a file readable only by its owner (0600).
func Protect(plain []byte, _ bool) ([]byte, error) { return append([]byte("plain:"), plain...), nil }

func Unprotect(enc []byte) ([]byte, error) {
	if len(enc) < 6 || string(enc[:6]) != "plain:" {
		return nil, errors.New("unknown credential format")
	}
	return enc[6:], nil
}

func RestrictDir(string) error { return nil }
