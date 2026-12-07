package ui

import (
	"slices"
	"testing"

	"github.com/Imbecile6197/klient/internal/config"
)

// A saved account that cannot be opened stays listed, in the config order,
// once, and only while it is a saved account.
func TestMarkSignedOut(t *testing.T) {
	a := &App{cfg: config.Config{Accounts: []string{"one", "two", "three"}}}
	a.markSignedOut("three")
	a.markSignedOut("one")
	a.markSignedOut("ONE")
	a.markSignedOut("removed")
	if want := []string{"one", "three"}; !slices.Equal(a.signedOut, want) {
		t.Fatalf("signedOut = %v, want %v", a.signedOut, want)
	}
	a.signedOut = withoutAccount(a.signedOut, "One")
	if want := []string{"three"}; !slices.Equal(a.signedOut, want) {
		t.Fatalf("after login = %v, want %v", a.signedOut, want)
	}
}
