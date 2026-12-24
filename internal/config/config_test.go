package config

import "testing"

func TestSocketURL(t *testing.T) {
	cases := map[string]string{
		"https://imp.example.com":      "wss://imp.example.com/agent-ws",
		"https://imp.example.com/app/": "wss://imp.example.com/app/agent-ws",
		"http://localhost:8787":        "ws://localhost:8787/agent-ws",
	}
	for in, want := range cases {
		if got, err := SocketURL(in, false); err != nil || got != want {
			t.Errorf("%s: got %s %v", in, got, err)
		}
	}
	if _, err := SocketURL("http://imp.example.com", false); err == nil {
		t.Error("plain http to a remote server must be refused")
	}
	if b, _ := HTTPBase("https://imp.example.com/", false); b != "https://imp.example.com" {
		t.Errorf("base: %s", b)
	}
}
