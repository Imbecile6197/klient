package imapmail

import (
	"reflect"
	"testing"

	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/Imbecile6197/klient/internal/config"
	"github.com/Imbecile6197/klient/internal/protonmail"
)

func TestGmailConv(t *testing.T) {
	const thrid = 1278455344230334865
	id, ok := gmailThreadOf(gmailConv(thrid))
	if !ok || id != thrid {
		t.Fatalf("round trip: %d %v", id, ok)
	}
	for _, bad := range []string{"", "t.abc", "g.", "g.zz", "g.0"} {
		if _, ok := gmailThreadOf(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestApplyGmail(t *testing.T) {
	a := &Account{set: config.MailServer{Kind: "gmail"}}
	a.userBoxes = []protonmail.UserLabel{a.userBox("Work/Clients", "Work/Clients"), a.userBox("Nákup", "Nákup")}
	s := protonmail.Summary{ConversationID: "t.x", LabelIDs: []string{protonmail.InboxID}}
	a.applyGmail(&s, &imapclient.FetchMessageBuffer{
		GmailThreadID: 42,
		GmailLabels:   []string{`\Inbox`, `\Important`, `\Starred`, "Work/Clients", "Nákup", "Unknown"},
	})
	if s.ConversationID != gmailConv(42) {
		t.Errorf("conversation %q", s.ConversationID)
	}
	want := []string{protonmail.InboxID, protonmail.StarredID, folderID("Work/Clients"), folderID("Nákup")}
	if !reflect.DeepEqual(s.LabelIDs, want) {
		t.Errorf("labels %v, want %v", s.LabelIDs, want)
	}
	// Without Gmail's data the References thread stays.
	s2 := protonmail.Summary{ConversationID: "t.x"}
	a.applyGmail(&s2, &imapclient.FetchMessageBuffer{})
	if s2.ConversationID != "t.x" || len(s2.LabelIDs) != 0 {
		t.Errorf("changed without data: %+v", s2)
	}
}

func TestGmailQuery(t *testing.T) {
	for in, want := range map[string]string{
		"has:attachment":           "has:attachment",
		"has: attachment":          "has:attachment",
		"  from:  jan   has: pdf ": "from:jan has:pdf",
		"faktura":                  "faktura",
		"in: inbox newer_than: 7d": "in:inbox newer_than:7d",
	} {
		if got := gmailQuery(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestPlausibleQuota(t *testing.T) {
	for _, c := range []struct {
		usage, limit int64
		want         bool
	}{
		{96468992, 419430400, true},  // Gmail: 92 of 400 GiB
		{0, 7881299347898368, false}, // Google Workspace pooled storage
		{5, 0, false},
		{0, 1048576, false},
	} {
		if got := plausibleQuota(c.usage, c.limit); got != c.want {
			t.Errorf("%d/%d: %v", c.usage, c.limit, got)
		}
	}
}
