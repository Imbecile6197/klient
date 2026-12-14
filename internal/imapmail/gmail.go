package imapmail

// Gmail's own IMAP extensions (X-GM-EXT-1). Klient's copy of go-imap in
// third_party/go-imap knows them. Without them Klient guessed Gmail's threads
// from the References header and found their messages through Gmail's
// search, which takes in new mail only after a while; labels were found by
// looking for the same Message-ID in each label's mailbox.
// https://developers.google.com/gmail/imap/imap-extensions

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/Imbecile6197/klient/internal/protonmail"
)

// fetchMetaGmail is fetchMeta plus Gmail's thread ID and labels.
var fetchMetaGmail = func() *imap.FetchOptions {
	o := *fetchMeta
	o.GmailThreadID, o.GmailLabels = true, true
	return &o
}()

// gmExt reports whether c talks to Gmail with its IMAP extensions.
func (a *Account) gmExt(c *imapclient.Client) bool {
	return a.gmail() && c.Caps().Has(imapclient.CapGmailExt)
}

// metaOpts is what Klient fetches for a message summary on c.
func (a *Account) metaOpts(c *imapclient.Client) *imap.FetchOptions {
	if a.gmExt(c) {
		return fetchMetaGmail
	}
	return fetchMeta
}

// gmailConv is the conversation ID of a Gmail thread: the same grouping as
// in Gmail on the web and on phones.
func gmailConv(thrid uint64) string {
	return "g." + strconv.FormatUint(thrid, 16)
}

func gmailThreadOf(conversationID string) (uint64, bool) {
	if !strings.HasPrefix(conversationID, "g.") {
		return 0, false
	}
	id, err := strconv.ParseUint(conversationID[2:], 16, 64)
	return id, err == nil && id != 0
}

// applyGmail sets the thread and the labels Gmail reported for a message.
func (a *Account) applyGmail(s *protonmail.Summary, m *imapclient.FetchMessageBuffer) {
	if m.GmailThreadID != 0 {
		s.ConversationID = gmailConv(m.GmailThreadID)
	}
	if len(m.GmailLabels) == 0 {
		return
	}
	a.meta.RLock()
	known := map[string]bool{}
	for _, l := range a.userBoxes {
		known[l.ID] = true
	}
	a.meta.RUnlock()
	have := map[string]bool{}
	for _, l := range s.LabelIDs {
		have[l] = true
	}
	for _, l := range m.GmailLabels {
		id := ""
		switch {
		case l == `\Starred`:
			id = protonmail.StarredID
		case strings.HasPrefix(l, `\`):
			continue // Inbox, Sent, Important…: the folders say these
		default:
			id = folderID(l)
			if !known[id] {
				continue
			}
		}
		if !have[id] {
			have[id] = true
			s.LabelIDs = append(s.LabelIDs, id)
		}
	}
}

// operatorSpace is a space after a search operator ("has: attachment"),
// which Gmail reads as an empty operator and a separate word.
var operatorSpace = regexp.MustCompile(`(^|\s)([a-zA-Z_-]+):\s+`)

// gmailQuery turns what was typed into a Gmail search.
func gmailQuery(q string) string {
	q = strings.Join(strings.Fields(q), " ")
	return operatorSpace.ReplaceAllString(q, "$1$2:")
}
