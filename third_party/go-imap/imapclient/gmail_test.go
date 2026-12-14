package imapclient_test

import (
	"bufio"
	"net"
	"reflect"
	"strings"
	"testing"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// gmailScript answers each command line with replies[i] (the tag is put in
// place of "TAG") and records what the client sent.
func gmailScript(t *testing.T, replies []string) (*imapclient.Client, *[]string) {
	t.Helper()
	cc, sc := net.Pipe()
	var sent []string
	go func() {
		defer sc.Close()
		sc.Write([]byte("* OK [CAPABILITY IMAP4rev1 X-GM-EXT-1 UIDPLUS] ready\r\n"))
		r := bufio.NewReader(sc)
		for _, reply := range replies {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if strings.HasSuffix(line, "}") { // synchronizing literal
				sc.Write([]byte("+ go\r\n"))
				rest, _ := r.ReadString('\n')
				line += "\r\n" + strings.TrimRight(rest, "\r\n")
			}
			sent = append(sent, line)
			tag := strings.Fields(line)[0]
			sc.Write([]byte(strings.ReplaceAll(reply, "TAG", tag)))
		}
	}()
	c := imapclient.New(cc, nil)
	t.Cleanup(func() { c.Close() })
	if err := c.WaitGreeting(); err != nil {
		t.Fatal(err)
	}
	return c, &sent
}

func TestGmailFetch(t *testing.T) {
	c, sent := gmailScript(t, []string{
		"* 1 FETCH (UID 7 X-GM-THRID 1278455344230334865 X-GM-MSGID 1278455344230334866 X-GM-LABELS (\\Inbox \\Important \"Work/Clients\" \"&AQ0-eské\" Plain))\r\nTAG OK done\r\n",
	})
	msgs, err := c.Fetch(imap.UIDSetNum(7), &imap.FetchOptions{GmailThreadID: true, GmailMsgID: true, GmailLabels: true}).Collect()
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 {
		t.Fatalf("got %d messages", len(msgs))
	}
	m := msgs[0]
	if m.GmailThreadID != 1278455344230334865 || m.GmailMsgID != 1278455344230334866 {
		t.Errorf("ids: %d %d", m.GmailThreadID, m.GmailMsgID)
	}
	want := []string{`\Inbox`, `\Important`, "Work/Clients", "české", "Plain"}
	if !reflect.DeepEqual(m.GmailLabels, want) {
		t.Errorf("labels: %q, want %q", m.GmailLabels, want)
	}
	for _, item := range []string{"X-GM-THRID", "X-GM-MSGID", "X-GM-LABELS"} {
		if !strings.Contains((*sent)[0], item) {
			t.Errorf("%s not requested: %s", item, (*sent)[0])
		}
	}
}

func TestGmailSearchAndStore(t *testing.T) {
	c, sent := gmailScript(t, []string{
		"* SEARCH 3 5\r\nTAG OK done\r\n",
		"* SEARCH 9\r\nTAG OK done\r\n",
		"* 1 FETCH (UID 5 X-GM-LABELS (\\Inbox \"Nákup\"))\r\nTAG OK done\r\n",
	})
	res, err := c.UIDSearch(&imap.SearchCriteria{GmailThreadID: 1278455344230334865}, nil).Wait()
	if err != nil {
		t.Fatal(err)
	}
	if got := res.AllUIDs(); len(got) != 2 {
		t.Errorf("uids %v", got)
	}
	if _, err := c.UIDSearch(&imap.SearchCriteria{GmailRaw: "from:eva has:attachment"}, nil).Wait(); err != nil {
		t.Fatal(err)
	}
	if err := c.StoreGmailLabels(imap.UIDSetNum(5), imap.StoreFlagsAdd, []string{"Nákup", `\Starred`}).Close(); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix((*sent)[0], "UID SEARCH X-GM-THRID 1278455344230334865") {
		t.Errorf("thread search: %s", (*sent)[0])
	}
	if !strings.HasSuffix((*sent)[1], `UID SEARCH X-GM-RAW "from:eva has:attachment"`) {
		t.Errorf("raw search: %s", (*sent)[1])
	}
	if !strings.HasSuffix((*sent)[2], `UID STORE 5 +X-GM-LABELS ("N&AOE-kup" \Starred)`) {
		t.Errorf("store: %s", (*sent)[2])
	}
}
