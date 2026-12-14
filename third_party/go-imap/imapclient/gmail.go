package imapclient

// Gmail IMAP extensions (X-GM-EXT-1), added for Klient.
// https://developers.google.com/gmail/imap/imap-extensions

import (
	"fmt"
	"strings"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/internal/imapwire"
	"github.com/emersion/go-imap/v2/internal/utf7"
)

// CapGmailExt is the capability of Gmail's IMAP extensions.
const CapGmailExt imap.Cap = "X-GM-EXT-1"

// FetchItemDataGmailMsgID holds data returned by FETCH X-GM-MSGID.
type FetchItemDataGmailMsgID struct {
	ID uint64
}

func (FetchItemDataGmailMsgID) fetchItemData() {}

// FetchItemDataGmailThreadID holds data returned by FETCH X-GM-THRID.
type FetchItemDataGmailThreadID struct {
	ID uint64
}

func (FetchItemDataGmailThreadID) fetchItemData() {}

// FetchItemDataGmailLabels holds data returned by FETCH X-GM-LABELS.
// System labels keep their backslash ("\Inbox", "\Important"); user labels
// are decoded from modified UTF-7 like mailbox names.
type FetchItemDataGmailLabels struct {
	Labels []string
}

func (FetchItemDataGmailLabels) fetchItemData() {}

func readGmailLabels(dec *imapwire.Decoder) ([]string, error) {
	labels := []string{}
	err := dec.ExpectList(func() error {
		var s string
		if dec.Special('\\') {
			if !dec.ExpectAtom(&s) {
				return dec.Err()
			}
			labels = append(labels, `\`+s)
			return nil
		}
		if !dec.ExpectAString(&s) {
			return dec.Err()
		}
		if !strings.HasPrefix(s, `\`) {
			if d, err := utf7.Decode(s); err == nil {
				s = d
			}
		}
		labels = append(labels, s)
		return nil
	})
	return labels, err
}

// StoreGmailLabels adds, removes or sets Gmail labels of messages with
// STORE X-GM-LABELS. System labels are given with their backslash.
func (c *Client) StoreGmailLabels(numSet imap.NumSet, op imap.StoreFlagsOp, labels []string) *FetchCommand {
	cmd := &FetchCommand{
		numSet: numSet,
		msgs:   make(chan *FetchMessageData, 128),
	}
	enc := c.beginCommand(uidCmdName("STORE", imapwire.NumSetKind(numSet)), cmd)
	enc.SP().NumSet(numSet).SP()
	switch op {
	case imap.StoreFlagsSet:
	case imap.StoreFlagsAdd:
		enc.Special('+')
	case imap.StoreFlagsDel:
		enc.Special('-')
	default:
		panic(fmt.Errorf("imapclient: unknown store flags op: %v", op))
	}
	enc.Atom("X-GM-LABELS").SP().List(len(labels), func(i int) {
		if l := labels[i]; strings.HasPrefix(l, `\`) {
			enc.Atom(l)
		} else {
			enc.Mailbox(l)
		}
	})
	enc.end()
	return cmd
}
