package pairing

import "testing"

func TestNormalizeCode(t *testing.T) {
	for in, want := range map[string]string{"abcd-efgh": "ABCD-EFGH", " ABCDEFGH ": "ABCD-EFGH", "AB CD-EFGH": "ABCD-EFGH", "ABCD-EFG": "", "ABC0-EFGH": "", "": ""} {
		if got := NormalizeCode(in); got != want {
			t.Errorf("NormalizeCode(%q)=%q want %q", in, got, want)
		}
	}
}
