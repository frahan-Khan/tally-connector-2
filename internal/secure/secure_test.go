package secure

import (
	"bytes"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	for _, user := range []bool{false, true} {
		roundTrip(t, user)
	}
}

func roundTrip(t *testing.T, userScope bool) {
	enc, err := Protect([]byte("secret-value"), userScope)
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
