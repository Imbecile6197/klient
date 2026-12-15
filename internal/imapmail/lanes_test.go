package imapmail

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/Imbecile6197/klient/internal/mailbox"
	"github.com/Imbecile6197/klient/internal/protonmail"
)

// Background work runs on its own connection: a stuck background operation
// does not hold up listing, and closing does not wait for it.
func TestBackgroundLaneAndClose(t *testing.T) {
	set, u, _ := startServers(t)
	appendMsg(t, u, "INBOX", hello)
	ctx := context.Background()
	acc, err := Open(ctx, set, "tajne")
	if err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	go func() {
		_ = acc.withBg(func(c *imapclient.Client) error {
			close(started)
			<-c.Closed() // a server that does not answer: only cutting the connection ends it
			return nil
		})
	}()
	<-started

	start := time.Now()
	list, err := acc.List(ctx, protonmail.InboxID, 0, 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %d %v", len(list), err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("listing waited for the background connection: %s", d)
	}

	start = time.Now()
	done := make(chan struct{})
	go func() {
		acc.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not return")
	}
	if d := time.Since(start); d > 8*time.Second {
		t.Errorf("Close took %s", d)
	}
}

func TestBackgroundListWorks(t *testing.T) {
	set, u, _ := startServers(t)
	appendMsg(t, u, "INBOX", hello)
	acc, err := Open(context.Background(), set, "tajne")
	if err != nil {
		t.Fatal(err)
	}
	defer acc.Close()
	l, err := acc.List(mailbox.Background(context.Background()), protonmail.InboxID, 0, 10)
	if err != nil || len(l) != 1 {
		t.Fatalf("background list: %d %v", len(l), err)
	}
	if acc.bgC == nil || acc.bgC == acc.c {
		t.Error("background work did not get its own connection")
	}
	if _, err := acc.UnreadCounts(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// Callers asking for unread counts at the same time share one answer, and
// marking a message read makes the next call ask again.
func TestUnreadCountsShared(t *testing.T) {
	set, u, _ := startServers(t)
	appendMsg(t, u, "INBOX", hello)
	acc, err := Open(context.Background(), set, "tajne")
	if err != nil {
		t.Fatal(err)
	}
	defer acc.Close()
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m, err := acc.UnreadCounts(context.Background())
			if err != nil || m[protonmail.InboxID] != 1 {
				t.Errorf("counts %v %v", m, err)
			}
		}()
	}
	wg.Wait()
	list, _ := acc.List(context.Background(), protonmail.InboxID, 0, 10)
	if err := acc.MarkRead(context.Background(), list[0].ID); err != nil {
		t.Fatal(err)
	}
	m, err := acc.UnreadCounts(context.Background())
	if err != nil || m[protonmail.InboxID] != 0 {
		t.Fatalf("after reading: %v %v", m, err)
	}
}

func TestLockCtxGivesUp(t *testing.T) {
	var mu sync.Mutex
	mu.Lock()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := lockCtx(ctx, &mu); err == nil {
		t.Fatal("got the lock while it was held")
	}
	mu.Unlock()
	// The lock taken after giving up must have been released again.
	done := make(chan struct{})
	go func() {
		mu.Lock()
		mu.Unlock()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("lock not released after giving up")
	}
	if err := lockCtx(context.Background(), &mu); err != nil {
		t.Fatal(err)
	}
	mu.Unlock()
}
