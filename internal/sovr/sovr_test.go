package sovr

import "testing"

// TestDefaultHDPath pins the path. A change gives a different account for the
// same mnemonic.
func TestDefaultHDPath(t *testing.T) {
	if want := "m/44'/118'/0'/0/0"; DefaultHDPath != want {
		t.Fatalf("DefaultHDPath = %q, want %q", DefaultHDPath, want)
	}
}
