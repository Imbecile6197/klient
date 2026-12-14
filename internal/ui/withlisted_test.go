package ui

import (
	"testing"

	"github.com/Imbecile6197/klient/internal/protonmail"
)

func TestWithListed(t *testing.T) {
	conv := []protonmail.Summary{
		{ID: "a", ExternalID: "1@x", Time: 10},
		{ID: "b", ExternalID: "2@x", Time: 20},
	}
	listed := []protonmail.Summary{
		{ID: "c", ExternalID: "3@x", Time: 30}, // new, not yet in the server's index
		{ID: "b", ExternalID: "2@x", Time: 20}, // same message
		{ID: "z", ExternalID: "1@x", Time: 10}, // copy of a in another folder
	}
	got := withListed(conv, listed)
	if len(got) != 3 || got[0].ID != "a" || got[1].ID != "b" || got[2].ID != "c" {
		t.Fatalf("got %+v", got)
	}
}
