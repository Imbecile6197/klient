//go:build probe

package imapmail

// Read-only check of Gmail's IMAP extensions on the real account in the
// config. Prints only counts: no subjects, addresses or contents.
//   go test -c -tags probe -o /tmp/imap.probe ./internal/imapmail && /tmp/imap.probe -test.run GmailProbe -test.v

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/Imbecile6197/klient/internal/config"
	"github.com/Imbecile6197/klient/internal/protonmail"
	"github.com/Imbecile6197/klient/internal/secrets"
)

func TestGmailProbe(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	var set *config.MailServer
	for i := range cfg.MailServers {
		if cfg.MailServers[i].Kind == "gmail" {
			set = &cfg.MailServers[i]
		}
	}
	if set == nil {
		t.Skip("no Gmail account")
	}
	pw, err := secrets.LoadMailPassword(set.ID())
	if err != nil {
		t.Fatal(err)
	}
	a := &Account{set: *set, password: pw, lim: defaultLimits} // no cache: nothing is written
	c, err := a.dial()
	if err != nil {
		t.Fatal(err)
	}
	a.c = c
	defer a.Close()
	if err := a.loadFolders(); err != nil {
		t.Fatal(err)
	}
	t.Logf("X-GM-EXT-1: %v, labels: %d", c.Caps().Has(imapclient.CapGmailExt), len(a.userBoxes))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	start := time.Now()
	list, err := a.List(ctx, protonmail.InboxID, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	gThreads, withLabels := 0, 0
	for _, s := range list {
		if strings.HasPrefix(s.ConversationID, "g.") {
			gThreads++
		}
		for _, l := range s.LabelIDs {
			if strings.HasPrefix(l, "f.") {
				withLabels++
				break
			}
		}
	}
	threads := protonmail.GroupThreads(list)
	t.Logf("inbox: %d messages in %s, %d with a Gmail thread ID, %d with a user label, %d conversations",
		len(list), time.Since(start).Round(time.Millisecond), gThreads, withLabels, len(threads))

	checked := 0
	for _, th := range threads {
		if checked == 8 {
			break
		}
		checked++
		start := time.Now()
		msgs, err := a.ThreadMessages(ctx, th.ConversationID, false)
		if err != nil {
			t.Errorf("thread: %v", err)
			continue
		}
		missing := 0
		got := map[string]bool{}
		for _, m := range msgs {
			got[m.ExternalID] = true
		}
		for _, m := range th.Messages {
			if !got[m.ExternalID] {
				missing++
			}
		}
		t.Logf("conversation %d: %d in the inbox list, %d in the whole thread, %d from the list missing (%s)",
			checked, len(th.Messages), len(msgs), missing, time.Since(start).Round(time.Millisecond))
	}

	for _, q := range []string{"in:inbox", "has:attachment", "newer_than:7d"} {
		start := time.Now()
		res, err := a.Search(ctx, protonmail.AllMailID, q, 50)
		if err != nil {
			t.Errorf("search %q: %v", q, err)
			continue
		}
		t.Logf("search %q: %d results (%s)", q, len(res), time.Since(start).Round(time.Millisecond))
	}
}

func TestGmailFoldersProbe(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	var set *config.MailServer
	for i := range cfg.MailServers {
		if cfg.MailServers[i].Kind == "gmail" {
			set = &cfg.MailServers[i]
		}
	}
	if set == nil {
		t.Skip("no Gmail account")
	}
	pw, err := secrets.LoadMailPassword(set.ID())
	if err != nil {
		t.Fatal(err)
	}
	a := &Account{set: *set, password: pw, lim: defaultLimits}
	c, err := a.dial()
	if err != nil {
		t.Fatal(err)
	}
	a.c = c
	defer a.Close()
	if err := a.loadFolders(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	ids := []string{}
	for id := range a.roles {
		ids = append(ids, id)
	}
	for _, u := range a.userBoxes {
		ids = append(ids, u.ID)
	}
	for i, id := range ids {
		start := time.Now()
		list, err := a.List(ctx, id, 0, 50)
		name := id
		if strings.HasPrefix(id, "f.") {
			name = "label " + string(rune('A'+i))
		}
		t.Logf("%s: %d messages, err=%v (%s)", name, len(list), err, time.Since(start).Round(time.Millisecond))
		if len(list) > 0 {
			start := time.Now()
			ms, err := a.ThreadMessages(ctx, list[0].ConversationID, false)
			t.Logf("   newest thread: %d messages, err=%v (%s)", len(ms), err, time.Since(start).Round(time.Millisecond))
		}
	}
	start := time.Now()
	n, err := a.UnreadCounts(ctx)
	t.Logf("unread counts: %d folders, err=%v (%s)", len(n), err, time.Since(start).Round(time.Millisecond))
}

func TestGmailThreadTimingProbe(t *testing.T) {
	cfg, _ := config.Load()
	var set *config.MailServer
	for i := range cfg.MailServers {
		if cfg.MailServers[i].Kind == "gmail" {
			set = &cfg.MailServers[i]
		}
	}
	if set == nil {
		t.Skip()
	}
	pw, _ := secrets.LoadMailPassword(set.ID())
	a := &Account{set: *set, password: pw, lim: defaultLimits}
	c, err := a.dial()
	if err != nil {
		t.Fatal(err)
	}
	a.c = c
	defer a.Close()
	_ = a.loadFolders()
	list, _ := a.List(context.Background(), protonmail.InboxID, 0, 5)
	thrid, _ := gmailThreadOf(list[0].ConversationID)
	for round := 0; round < 3; round++ {
		for _, f := range []string{protonmail.InboxID, protonmail.SentID, protonmail.ArchiveID, protonmail.SnoozedID} {
			mb, err := a.mailboxOf(f)
			if err != nil {
				continue
			}
			t0 := time.Now()
			sel, err := c.Select(mb, nil).Wait()
			t1 := time.Now()
			res, err2 := c.UIDSearch(&imap.SearchCriteria{GmailThreadID: thrid}, nil).Wait()
			t2 := time.Now()
			found, err3 := a.fetchUIDs(c, mb, sel.UIDValidity, res.AllUIDs())
			t3 := time.Now()
			t.Logf("round %d %s: select %s, search %s (%d), fetch %s (%d) %v %v %v", round, f,
				t1.Sub(t0).Round(time.Millisecond), t2.Sub(t1).Round(time.Millisecond), len(res.AllUIDs()),
				t3.Sub(t2).Round(time.Millisecond), len(found), err, err2, err3)
		}
	}
}

func TestGmailRefreshProbe(t *testing.T) {
	cfg, _ := config.Load()
	var set *config.MailServer
	for i := range cfg.MailServers {
		if cfg.MailServers[i].Kind == "gmail" {
			set = &cfg.MailServers[i]
		}
	}
	if set == nil {
		t.Skip()
	}
	pw, _ := secrets.LoadMailPassword(set.ID())
	a := &Account{set: *set, password: pw, lim: defaultLimits}
	c, err := a.dial()
	if err != nil {
		t.Fatal(err)
	}
	a.c = c
	defer a.Close()
	_ = a.loadFolders()
	t.Logf("QUOTA: %v, STATUS=SIZE: %v", c.Caps().Has(imap.CapQuota), c.Caps().Has(imap.CapStatusSize))
	start := time.Now()
	err = a.RefreshUser(context.Background())
	t.Logf("RefreshUser: %s, err=%v, quota known: %v", time.Since(start).Round(time.Millisecond), err, a.Storage().Max > 0)
}

func TestGmailIdleProbe(t *testing.T) {
	cfg, _ := config.Load()
	var set *config.MailServer
	for i := range cfg.MailServers {
		if cfg.MailServers[i].Kind == "gmail" {
			set = &cfg.MailServers[i]
		}
	}
	if set == nil {
		t.Skip()
	}
	pw, _ := secrets.LoadMailPassword(set.ID())
	a := &Account{set: *set, password: pw, lim: defaultLimits}
	c, err := a.dial()
	if err != nil {
		t.Fatal(err)
	}
	a.c = c
	_ = a.loadFolders()
	ctx := context.Background()
	timeList := func(label string) {
		for i := 0; i < 3; i++ {
			start := time.Now()
			l, err := a.List(ctx, protonmail.InboxID, 0, 100)
			t.Logf("%s List %d: %d msgs %s %v", label, i, len(l), time.Since(start).Round(time.Millisecond), err)
		}
	}
	timeList("alone")
	ictx, cancel := context.WithCancel(ctx)
	_ = a.Events(ictx, func(protonmail.Summary) {}, func() {})
	time.Sleep(5 * time.Second)
	timeList("with IDLE")
	cancel()
	start := time.Now()
	a.Close()
	t.Logf("Close: %s", time.Since(start).Round(time.Millisecond))
}

func TestGmailQuotaProbe(t *testing.T) {
	cfg, _ := config.Load()
	var set *config.MailServer
	for i := range cfg.MailServers {
		if cfg.MailServers[i].Kind == "gmail" {
			set = &cfg.MailServers[i]
		}
	}
	if set == nil {
		t.Skip()
	}
	pw, _ := secrets.LoadMailPassword(set.ID())
	a := &Account{set: *set, password: pw, lim: defaultLimits}
	c, err := a.dial()
	if err != nil {
		t.Fatal(err)
	}
	a.c = c
	_ = a.loadFolders()
	ctx := context.Background()
	list := func(label string) {
		start := time.Now()
		l, err := a.List(ctx, protonmail.InboxID, 0, 100)
		t.Logf("%s: List %d msgs %s %v", label, len(l), time.Since(start).Round(time.Millisecond), err)
	}
	list("before quota")
	start := time.Now()
	qs, err := c.GetQuotaRoot("INBOX").Wait()
	t.Logf("GETQUOTAROOT: %d roots %s %v", len(qs), time.Since(start).Round(time.Millisecond), err)
	list("after quota 1")
	list("after quota 2")
	start = time.Now()
	err = c.Noop().Wait()
	t.Logf("NOOP %s %v", time.Since(start).Round(time.Millisecond), err)
	start = time.Now()
	a.Close()
	t.Logf("Close: %s", time.Since(start).Round(time.Millisecond))
}

// Search the way the UI does (Inbox searches all mail). Counts only.
func TestGmailSearchProbe(t *testing.T) {
	cfg, _ := config.Load()
	var set *config.MailServer
	for i := range cfg.MailServers {
		if cfg.MailServers[i].Kind == "gmail" {
			set = &cfg.MailServers[i]
		}
	}
	if set == nil {
		t.Skip()
	}
	pw, _ := secrets.LoadMailPassword(set.ID())
	a := &Account{set: *set, password: pw, lim: defaultLimits}
	c, err := a.dial()
	if err != nil {
		t.Fatal(err)
	}
	a.c = c
	defer a.Close()
	_ = a.loadFolders()
	t.Logf("All Mail mapped: %v, gmExt: %v", a.HasFolder(protonmail.AllMailID), a.gmExt(c))
	for _, q := range []string{"has:attachment", "has: attachment", "newer_than:30d", "faktura"} {
		for _, f := range []string{protonmail.AllMailID, protonmail.InboxID} {
			start := time.Now()
			res, err := a.Search(context.Background(), f, q, 3000)
			t.Logf("%q in %s: %d results, err=%v, %s", q, f, len(res), err, time.Since(start).Round(time.Millisecond))
		}
	}
}

// Raw QUOTA answers of all Gmail accounts. Numbers only.
func TestGmailQuotaRawProbe(t *testing.T) {
	cfg, _ := config.Load()
	for i := range cfg.MailServers {
		set := cfg.MailServers[i]
		if set.Kind != "gmail" {
			continue
		}
		pw, _ := secrets.LoadMailPassword(set.ID())
		a := &Account{set: set, password: pw, lim: defaultLimits}
		c, err := a.dial()
		if err != nil {
			t.Fatal(err)
		}
		qs, err := c.GetQuotaRoot("INBOX").Wait()
		t.Logf("account %d: err=%v", i, err)
		for _, q := range qs {
			for res, r := range q.Resources {
				t.Logf("  root %q %s: usage %d, limit %d (units of 1 KiB → %.2f / %.2f GiB)", q.Root, res, r.Usage, r.Limit, float64(r.Usage)/1048576, float64(r.Limit)/1048576)
			}
		}
		c.Close()
	}
}

// How long UnreadCounts takes on each Gmail account. Times and folder
// counts only.
func TestGmailUnreadProbe(t *testing.T) {
	cfg, _ := config.Load()
	for i := range cfg.MailServers {
		set := cfg.MailServers[i]
		if set.Kind != "gmail" {
			continue
		}
		pw, _ := secrets.LoadMailPassword(set.ID())
		a, err := Open(context.Background(), set, pw)
		if err != nil {
			t.Fatal(err)
		}
		for round := 0; round < 3; round++ {
			a.forgetUnread()
			start := time.Now()
			m, err := a.UnreadCounts(context.Background())
			t.Logf("account %d round %d: %d folders in %s, err=%v", i, round, len(m), time.Since(start).Round(time.Millisecond), err)
		}
		a.Close()
	}
}

// STATUS UNSEEN time per role folder on the Workspace account. Times only.
func TestGmailStatusEachProbe(t *testing.T) {
	cfg, _ := config.Load()
	for i := range cfg.MailServers {
		set := cfg.MailServers[i]
		if set.Kind != "gmail" || i != 1 {
			continue
		}
		pw, _ := secrets.LoadMailPassword(set.ID())
		a := &Account{set: set, password: pw, lim: defaultLimits}
		c, err := a.dial()
		if err != nil {
			t.Fatal(err)
		}
		a.c = c
		_ = a.loadFolders()
		for id, mb := range a.roles {
			start := time.Now()
			st, err := c.Status(mb, &imap.StatusOptions{NumUnseen: true, NumMessages: true}).Wait()
			n := uint32(0)
			if st != nil && st.NumMessages != nil {
				n = *st.NumMessages
			}
			t.Logf("role %s: %d messages, %s, err=%v", id, n, time.Since(start).Round(time.Millisecond), err)
		}
		for j, u := range a.userBoxes {
			mb, _ := a.mailboxOf(u.ID)
			start := time.Now()
			_, err := c.Status(mb, &imap.StatusOptions{NumUnseen: true}).Wait()
			t.Logf("user box %d: %s, err=%v", j, time.Since(start).Round(time.Millisecond), err)
		}
		c.Close()
	}
}

func TestGmailStatusPipelineProbe(t *testing.T) {
	cfg, _ := config.Load()
	if len(cfg.MailServers) < 2 {
		t.Skip()
	}
	set := cfg.MailServers[1]
	pw, _ := secrets.LoadMailPassword(set.ID())
	a := &Account{set: set, password: pw, lim: defaultLimits}
	c, err := a.dial()
	if err != nil {
		t.Fatal(err)
	}
	a.c = c
	_ = a.loadFolders()
	var boxes []string
	for _, mb := range a.roles {
		boxes = append(boxes, mb)
	}
	for round := 0; round < 2; round++ {
		start := time.Now()
		for _, mb := range boxes {
			_, _ = c.Status(mb, &imap.StatusOptions{NumUnseen: true}).Wait()
		}
		t.Logf("one by one: %s", time.Since(start).Round(time.Millisecond))
		start = time.Now()
		var cmds []*imapclient.StatusCommand
		for _, mb := range boxes {
			cmds = append(cmds, c.Status(mb, &imap.StatusOptions{NumUnseen: true}))
		}
		for _, cmd := range cmds {
			_, _ = cmd.Wait()
		}
		t.Logf("all at once: %s", time.Since(start).Round(time.Millisecond))
	}
	start := time.Now()
	m, err := a.countUnread()
	t.Logf("countUnread: %d in %s (%v)", len(m), time.Since(start).Round(time.Millisecond), err)
	start = time.Now()
	m, err = a.countUnread()
	t.Logf("countUnread again: %d in %s (%v)", len(m), time.Since(start).Round(time.Millisecond), err)
	c.Close()
	a.Close()
}

// Storage as Klient shows it, for every Gmail account. Sizes only.
func TestGmailStorageProbe(t *testing.T) {
	cfg, _ := config.Load()
	for i := range cfg.MailServers {
		set := cfg.MailServers[i]
		if set.Kind != "gmail" {
			continue
		}
		pw, _ := secrets.LoadMailPassword(set.ID())
		a, err := Open(context.Background(), set, pw)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		err = a.RefreshUser(context.Background())
		st := a.Storage()
		t.Logf("account %d: used %.1f MiB, limit %.1f GiB, in %s, err=%v", i, float64(st.Used)/1048576, float64(st.Max)/(1<<30), time.Since(start).Round(time.Millisecond), err)
		a.Close()
	}
}

// Where opening a conversation spends its time. Times only.
func TestGmailOpenStepsProbe(t *testing.T) {
	cfg, _ := config.Load()
	for i := range cfg.MailServers {
		set := cfg.MailServers[i]
		if set.Kind != "gmail" {
			continue
		}
		pw, _ := secrets.LoadMailPassword(set.ID())
		a, err := Open(context.Background(), set, pw)
		if err != nil {
			t.Fatal(err)
		}
		a.cache = nil // always ask the server; never touch the user's cache
		ctx := context.Background()
		for round := 0; round < 2; round++ {
			start := time.Now()
			list, err := a.List(ctx, protonmail.InboxID, 0, 50)
			t.Logf("account %d round %d: List %d in %s (%v)", i, round, len(list), time.Since(start).Round(time.Millisecond), err)
			if len(list) == 0 {
				break
			}
			m := list[round%len(list)]
			start = time.Now()
			th, err := a.ThreadMessages(ctx, m.ConversationID, false)
			t.Logf("  ThreadMessages %d in %s (%v)", len(th), time.Since(start).Round(time.Millisecond), err)
			start = time.Now()
			_, _, err = a.raw(ctx, m.ID)
			t.Logf("  raw in %s (%v)", time.Since(start).Round(time.Millisecond), err)
		}
		_ = a.with(func(c *imapclient.Client) error {
			for _, mb := range []string{"INBOX", a.roles[protonmail.AllMailID], "INBOX", "INBOX"} {
				start := time.Now()
				_, err := c.Select(mb, nil).Wait()
				t.Logf("  SELECT (all mail=%v): %s (%v)", mb != "INBOX", time.Since(start).Round(time.Millisecond), err)
			}
			start := time.Now()
			err := c.Noop().Wait()
			t.Logf("  NOOP: %s (%v)", time.Since(start).Round(time.Millisecond), err)
			return nil
		})
		a.Close()
	}
}
