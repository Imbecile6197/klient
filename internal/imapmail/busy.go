package imapmail

import (
	"log"
	"runtime"
	"strings"
	"sync"
	"time"
)

// busyInfo records which operation holds the command connection, so that the
// log says what an operation waited for (opening a conversation waited 15 s
// on Gmail while the server itself answered in 0.4 s).
type busyInfo struct {
	mu    sync.Mutex
	who   string
	since time.Time
	last  string // the previous holder, for waits that just ended
}

// took runs right after the lock was taken; asked is when it was requested.
func (b *busyInfo) took(account string, asked time.Time) {
	who := caller()
	b.mu.Lock()
	prev := b.last
	b.who, b.since = who, time.Now()
	b.mu.Unlock()
	if wait := time.Since(asked); wait > 2*time.Second {
		log.Printf("IMAP %s: %s waited %s for the connection (last used by %s)", account, who, wait.Round(time.Millisecond), prev)
	}
}

func (b *busyInfo) released(account string) {
	b.mu.Lock()
	who, held := b.who, time.Since(b.since)
	b.last, b.who = who, ""
	b.mu.Unlock()
	if held > 5*time.Second {
		log.Printf("IMAP %s: %s held the connection for %s", account, who, held.Round(time.Millisecond))
	}
}

// caller names the Klient functions that called with, e.g.
// "ThreadMessages ← ui.(*mainView).openThread.func1".
func caller() string {
	pc := make([]uintptr, 8)
	n := runtime.Callers(4, pc) // skip Callers, caller, took, with
	frames := runtime.CallersFrames(pc[:n])
	var names []string
	for len(names) < 2 {
		f, more := frames.Next()
		name := f.Function
		if i := strings.LastIndex(name, "/"); i >= 0 {
			name = name[i+1:]
		}
		name = strings.TrimPrefix(name, "imapmail.(*Account).")
		if name != "" && !strings.HasPrefix(name, "with") && !strings.HasPrefix(name, "imapmail.(*Account).with") {
			names = append(names, name)
		}
		if !more {
			break
		}
	}
	return strings.Join(names, " ← ")
}
