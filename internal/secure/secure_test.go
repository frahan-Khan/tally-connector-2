package secure

import (
	"bytes"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	enc, err := Protect([]byte("secret-value"))
	if err != nil {
		t.Fatal(err)
	}
	if Supported && bytes.Contains(enc, []byte("secret-value")) {
		t.Fatal("credential stored in clear text")
	}
	got, err := Unprotect(enc)
	if err != nil || string(got) != "secret-value" {
		t.Fatalf("got %q %v", got, err)
	}
}
