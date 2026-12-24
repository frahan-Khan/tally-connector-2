// Package tally talks to TallyPrime's XML/HTTP server on this PC (127.0.0.1 only).
package tally

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"
)

// Error says whether a request may have reached TallyPrime (Sent) — then its outcome is unknown and it must never
// be retried blindly — or certainly did not (connection refused, nothing written).
type Error struct {
	Msg  string
	Sent bool
}

func (e *Error) Error() string { return e.Msg }

// Client posts XML to TallyPrime on the loopback interface. The agent never contacts other hosts on the LAN.
type Client struct{ HTTP *http.Client }

func NewClient() *Client {
	return &Client{HTTP: &http.Client{Transport: &http.Transport{
		Proxy:             nil, // never through a proxy
		DialContext:       (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		DisableKeepAlives: true,
	}}}
}

// Post sends xml to TallyPrime listening on 127.0.0.1:port and returns its decoded answer.
func (c *Client) Post(ctx context.Context, port int, xml string, timeout time.Duration) (string, error) {
	if port < 1 || port > 65535 {
		return "", &Error{Msg: "invalid port", Sent: false}
	}
	if timeout < 5*time.Second {
		timeout = 5 * time.Second
	}
	if timeout > 10*time.Minute {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	url := fmt.Sprintf("http://127.0.0.1:%d", port)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(xml))
	if err != nil {
		return "", &Error{Msg: err.Error()}
	}
	req.Header.Set("Content-Type", "text/xml; charset=utf-8")
	res, err := c.HTTP.Do(req)
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			return "", &Error{Msg: fmt.Sprintf("Cannot connect to TallyPrime on port %d of this PC. Make sure TallyPrime is running with its HTTP/XML server enabled on that port.", port)}
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return "", &Error{Msg: fmt.Sprintf("TallyPrime did not answer within %d seconds.", int(timeout.Seconds())), Sent: true}
		}
		return "", &Error{Msg: "Communication with TallyPrime failed: " + err.Error(), Sent: true}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	if err != nil {
		return "", &Error{Msg: "Reading TallyPrime's answer failed: " + err.Error(), Sent: true}
	}
	body := Decode(raw)
	if res.StatusCode != http.StatusOK {
		return "", &Error{Msg: fmt.Sprintf("TallyPrime answered HTTP %d", res.StatusCode), Sent: true}
	}
	return body, nil
}

var ctrl = regexp.MustCompile("[\x00-\x08\x0B\x0C\x0E-\x1F]")

// Decode handles UTF-8 and UTF-16 (with or without BOM) answers and drops characters that are invalid in XML.
func Decode(b []byte) string {
	var s string
	switch {
	case len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFE:
		s = utf16le(b[2:])
	case len(b) >= 2 && b[0] == 0xFE && b[1] == 0xFF:
		s = utf16be(b[2:])
	case len(b) >= 4 && b[1] == 0 && b[3] == 0:
		s = utf16le(b)
	default:
		s = string(bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF}))
	}
	return ctrl.ReplaceAllString(s, "")
}

func utf16le(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[2*i:])
	}
	return string(utf16.Decode(u))
}

func utf16be(b []byte) string {
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.BigEndian.Uint16(b[2*i:])
	}
	return string(utf16.Decode(u))
}
