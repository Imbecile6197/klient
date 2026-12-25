package imapmail

import (
	"context"
	"errors"
	"net/mail"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"

	"github.com/Imbecile6197/klient/internal/cache"
	"github.com/Imbecile6197/klient/internal/protonmail"
)

func withCache(t *testing.T, acc *Account) {
	t.Helper()
	c, err := cache.Open(filepath.Join(t.TempDir(), "c.db"), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	acc.cache = c
}

// makeDue moves the time of everything planned into the past.
func makeDue(acc *Account) {
	st := acc.loadLocal()
	past := time.Now().Add(-time.Minute).Unix()
	for id := range st.Scheduled {
		st.Scheduled[id] = past
	}
	for id := range st.Snoozed {
		st.Snoozed[id] = past
	}
	_ = acc.saveLocal(st)
}

// A scheduled message must leave as it was written: with its formatting,
// its hidden recipients (not shown to anyone) and as a reply in its thread.
func TestScheduledKeepsEverything(t *testing.T) {
	set, u, be := startServers(t)
	appendMsg(t, u, "INBOX", hello)
	ctx := context.Background()
	acc, err := Open(ctx, set, "tajne")
	if err != nil {
		t.Fatal(err)
	}
	defer acc.Close()
	withCache(t, acc)
	in, _ := acc.List(ctx, protonmail.InboxID, 0, 10)
	d := &protonmail.Draft{
		To: []*mail.Address{{Address: "petr@example.org"}}, BCC: []*mail.Address{{Address: "tajny@example.org"}},
		Subject: "Re: x", Body: "tučně", HTML: "<p><b>tučně</b></p>", DeliveryTime: time.Now().Add(time.Hour),
		ParentID: in[0].ID, Action: protonmail.ActionReply,
	}
	if err := acc.Send(ctx, d); err != nil {
		t.Fatal(err)
	}
	makeDue(acc)
	acc.runDue(ctx, nil)
	if len(be.mail) != 1 {
		t.Fatalf("sent %d messages", len(be.mail))
	}
	m := be.mail[0]
	if !strings.Contains(m, "text/html") {
		t.Error("the formatting was lost")
	}
	if !strings.Contains(m, "In-Reply-To: <abc@example.org>") || !strings.Contains(m, "References: <abc@example.org>") {
		t.Error("the message left its thread")
	}
	if !strings.Contains(strings.Join(be.rcpt, ","), "tajny@example.org") {
		t.Errorf("the hidden recipient was dropped: %v", be.rcpt)
	}
	if strings.Contains(m, "tajny@example.org") || strings.Contains(m, "X-Klient") {
		t.Error("the sent message gives away the hidden recipient or Klient's own headers")
	}
}

// A saved draft keeps its hidden recipients and its thread.
func TestDraftKeepsBccAndThread(t *testing.T) {
	set, u, be := startServers(t)
	appendMsg(t, u, "INBOX", hello)
	ctx := context.Background()
	acc, err := Open(ctx, set, "tajne")
	if err != nil {
		t.Fatal(err)
	}
	defer acc.Close()
	in, _ := acc.List(ctx, protonmail.InboxID, 0, 10)
	d := &protonmail.Draft{To: []*mail.Address{{Address: "petr@example.org"}}, BCC: []*mail.Address{{Address: "tajny@example.org"}},
		Subject: "Re: x", Body: "text", ParentID: in[0].ID, Action: protonmail.ActionReply, SignExternal: true}
	if err := acc.SaveDraft(ctx, d); err != nil {
		t.Fatal(err)
	}
	back, _, err := acc.OpenDraft(ctx, d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.BCC) != 1 || !back.SignExternal {
		t.Errorf("draft came back without Bcc or signing: %+v", back)
	}
	if err := acc.Send(ctx, back); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(be.mail[0], "abc@example.org"); n != 2 {
		t.Errorf("thread headers mention the parent %d times, want 2:\n%s", n, be.mail[0])
	}
}

// Filing the copy in Sent fails: the message has been sent all the same and
// must not be sent again.
func TestSentOnceWhenSentCopyFails(t *testing.T) {
	set, u, be := startServers(t)
	ctx := context.Background()
	acc, err := Open(ctx, set, "tajne")
	if err != nil {
		t.Fatal(err)
	}
	defer acc.Close()
	withCache(t, acc)
	d := &protonmail.Draft{To: []*mail.Address{{Address: "petr@example.org"}}, Subject: "s", Body: "text", DeliveryTime: time.Now().Add(time.Hour)}
	if err := acc.Send(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := u.Delete("Sent"); err != nil {
		t.Fatal(err)
	}
	makeDue(acc)
	for i := 0; i < 3; i++ {
		acc.runDue(ctx, nil)
	}
	if len(be.mail) != 1 {
		t.Fatalf("the message was sent %d times", len(be.mail))
	}
	var de *protonmail.DeliveredError
	err = acc.Send(ctx, &protonmail.Draft{To: d.To, Subject: "s", Body: "b"})
	if !errors.As(err, &de) || IsOffline(err) {
		t.Fatalf("want a DeliveredError, got %v", err)
	}
}

// Snoozed mail must come back even when the first try finds no connection
// or its folder cannot be read; it must not be forgotten.
func TestSnoozedNotForgottenOnFailure(t *testing.T) {
	set, u, _ := startServers(t)
	appendMsg(t, u, "INBOX", hello)
	ctx := context.Background()
	acc, err := Open(ctx, set, "tajne")
	if err != nil {
		t.Fatal(err)
	}
	defer acc.Close()
	withCache(t, acc)
	in, _ := acc.List(ctx, protonmail.InboxID, 0, 10)
	if err := acc.Snooze(ctx, []string{in[0].ConversationID}, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	makeDue(acc)
	port := acc.set.IMAPPort
	acc.set.IMAPPort = 1 // nothing listens there
	acc.c.Close()
	<-acc.c.Closed()
	acc.runDue(ctx, nil)
	if len(acc.loadLocal().Snoozed) != 1 {
		t.Fatal("the snoozed message was forgotten while offline")
	}
	acc.set.IMAPPort = port
	acc.runDue(ctx, nil)
	if l, _ := acc.List(ctx, protonmail.InboxID, 0, 10); len(l) != 1 {
		t.Fatalf("inbox has %d messages, want 1", len(l))
	}
}

// Mail to oneself is in Inbox and Sent with the same Message-ID.
func TestSnoozedMailToMyself(t *testing.T) {
	set, u, _ := startServers(t)
	appendMsg(t, u, "INBOX", hello)
	appendMsg(t, u, "Sent", hello)
	ctx := context.Background()
	acc, err := Open(ctx, set, "tajne")
	if err != nil {
		t.Fatal(err)
	}
	defer acc.Close()
	withCache(t, acc)
	in, _ := acc.List(ctx, protonmail.InboxID, 0, 10)
	if err := acc.Snooze(ctx, []string{in[0].ConversationID}, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	makeDue(acc)
	acc.runDue(ctx, nil)
	if l, _ := acc.List(ctx, protonmail.InboxID, 0, 10); len(l) != 1 {
		t.Fatalf("the snoozed message did not come back (%d in the inbox)", len(l))
	}
}

// "Clients/Archive" is the user's folder, not the account's archive.
func TestNestedFolderIsNoSystemFolder(t *testing.T) {
	set, u, _ := startServers(t)
	for _, mb := range []string{"Clients", "Clients/Archive"} {
		if err := u.Create(mb, nil); err != nil {
			t.Fatal(err)
		}
	}
	acc, err := Open(context.Background(), set, "tajne")
	if err != nil {
		t.Fatal(err)
	}
	defer acc.Close()
	if acc.HasFolder(protonmail.ArchiveID) {
		t.Error("the user's own nested folder became the archive")
	}
	found := false
	ls, _ := acc.UserLabels(context.Background())
	for _, l := range ls {
		found = found || l.Name == "Clients/Archive"
	}
	if !found {
		t.Error("the nested folder is not listed")
	}
}

// A folder made anew has other messages under the same UIDs: an old ID must
// not touch them.
func TestOldIDsDoNotTouchRecreatedFolder(t *testing.T) {
	set, u, _ := startServers(t)
	appendMsg(t, u, "Faktury", hello)
	ctx := context.Background()
	acc, err := Open(ctx, set, "tajne")
	if err != nil {
		t.Fatal(err)
	}
	defer acc.Close()
	var id string
	ls, _ := acc.UserLabels(ctx)
	for _, l := range ls {
		if l.Name == "Faktury" {
			m, _ := acc.List(ctx, l.ID, 0, 10)
			id = m[0].ID
		}
	}
	ref, err := parseID(id)
	if err != nil {
		t.Fatal(err)
	}
	old := makeID(ref.mailbox, ref.uidValidity+1, imap.UID(ref.uid))
	if err := acc.deleteIDs(old); err == nil {
		t.Error("deleting with an outdated ID succeeded")
	}
	if there, _ := acc.onServer(ctx, id); !there {
		t.Fatal("another message was deleted")
	}
}

// Those who got the message in a first attempt are left out of the next.
func TestPrepareSkipsDelivered(t *testing.T) {
	set, _, _ := startServers(t)
	ctx := context.Background()
	acc, err := Open(ctx, set, "tajne")
	if err != nil {
		t.Fatal(err)
	}
	defer acc.Close()
	d := &protonmail.Draft{To: []*mail.Address{{Address: "a@example.org"}, {Address: "b@example.org"}}, Subject: "s", Body: "b", Delivered: []string{"A@example.org"}}
	out, err := acc.prepare(ctx, d, parentRef{})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.keyed) != 0 || len(out.clear) != 1 || out.clear[0] != "b@example.org" {
		t.Fatalf("recipients %v %v", out.keyed, out.clear)
	}
}

// An encrypted draft this computer has no key for must not be opened as a
// message whose text is the error (it would be sent like that).
func TestUnreadableDraftIsNotOpened(t *testing.T) {
	set, u, be := startServers(t)
	appendMsg(t, u, "Drafts", "From: jan@example.cz\r\nTo: petr@example.org\r\nSubject: s\r\nMessage-ID: <e@example.cz>\r\nMIME-Version: 1.0\r\n"+
		"Content-Type: multipart/encrypted; protocol=\"application/pgp-encrypted\"; boundary=B\r\n\r\n"+
		"--B\r\nContent-Type: application/pgp-encrypted\r\n\r\nVersion: 1\r\n"+
		"--B\r\nContent-Type: application/octet-stream\r\n\r\n-----BEGIN PGP MESSAGE-----\r\n\r\nxx\r\n-----END PGP MESSAGE-----\r\n--B--\r\n")
	ctx := context.Background()
	acc, err := Open(ctx, set, "tajne")
	if err != nil {
		t.Fatal(err)
	}
	defer acc.Close()
	l, _ := acc.List(ctx, protonmail.DraftsID, 0, 10)
	if len(l) != 1 {
		t.Fatalf("%d drafts", len(l))
	}
	if d, _, err := acc.OpenDraft(ctx, l[0].ID); err == nil {
		t.Fatalf("opened with the text %q", d.Body)
	}
	if len(be.mail) != 0 {
		t.Fatal("something was sent")
	}
}

// The shared plan must not undo a change that is still being passed on.
func TestReplacePlanWaitsForChange(t *testing.T) {
	set, _, _ := startServers(t)
	acc, err := Open(context.Background(), set, "tajne")
	if err != nil {
		t.Fatal(err)
	}
	defer acc.Close()
	withCache(t, acc)
	started, release := make(chan struct{}), make(chan struct{})
	acc.OnPlanChange(func() { close(started); <-release })
	if err := acc.updateLocal(func(st *localState) { st.Scheduled["x"] = 5 }); err != nil {
		t.Fatal(err)
	}
	<-started
	empty := func(Plan) (Plan, bool) { return Plan{}, true }
	if acc.ReplacePlan(empty) || len(acc.Plan().Scheduled) != 1 {
		t.Fatal("the new change was undone")
	}
	close(release)
	for i := 0; i < 100 && !acc.ReplacePlan(empty); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if len(acc.Plan().Scheduled) != 0 {
		t.Fatal("the shared plan was never taken over")
	}
}
