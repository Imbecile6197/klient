package ui

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/Imbecile6197/klient/internal/cache"
	"github.com/Imbecile6197/klient/internal/config"
	"github.com/Imbecile6197/klient/internal/imapmail"
	"github.com/Imbecile6197/klient/internal/mailbox"
	"github.com/Imbecile6197/klient/internal/protonmail"
	"github.com/Imbecile6197/klient/internal/secrets"
)

// loginAcc is the part of an account that adoptDormant looks at.
type loginAcc struct {
	mailbox.Account
	user, id string
}

func (l loginAcc) Username() string { return l.user }
func (l loginAcc) UserID() string   { return l.id }

func ids(list []*dormant) string {
	var out []string
	for _, d := range list {
		out = append(out, d.id)
	}
	return strings.Join(out, ",")
}

// A signed-out account is listed in the order of the account list, and an
// account is listed once.
func TestMarkAndClearDormant(t *testing.T) {
	a := &App{cfg: config.Config{Accounts: []string{"alice", "bob", "imap:carol@example.org"}}}

	a.markDormant(&dormant{id: "imap:carol@example.org", reason: reasonPasswordRejected})
	a.markDormant(&dormant{id: "alice", reason: reasonNotInKeyring})
	if got := ids(a.dormant); got != "alice,imap:carol@example.org" {
		t.Fatalf("order = %s", got)
	}

	// A second verdict replaces the first one, it does not add an entry.
	a.markDormant(&dormant{id: "Alice", reason: reasonUnreachable})
	if len(a.dormant) != 2 || a.dormantOf("alice").reason != reasonUnreachable {
		t.Fatalf("replace failed: %s, %v", ids(a.dormant), a.dormantOf("alice").reason)
	}

	a.clearDormant("ALICE") // login names are not case sensitive
	if got := ids(a.dormant); got != "imap:carol@example.org" {
		t.Fatalf("after clear = %s", got)
	}
	a.clearDormant("nobody") // nothing to clear
	if a.dormantOf("") != nil {
		t.Error("the empty name matched an account")
	}
}

func TestDormantNames(t *testing.T) {
	d := &dormant{id: "imap:Bob@Example.org"}
	d.info = config.AccountInfo{}
	if d.address() != "Bob@Example.org" || d.title() != "Bob@Example.org" || !d.isIMAP() || d.kind() != mailbox.KindIMAP {
		t.Errorf("without info: %q %q %v %v", d.address(), d.title(), d.isIMAP(), d.kind())
	}
	d = &dormant{id: "alice", info: config.AccountInfo{Kind: "proton", Email: "alice@proton.me", Name: "Alice"}}
	if d.address() != "alice@proton.me" || d.title() != "Alice" || d.isIMAP() || d.kind() != mailbox.KindProton {
		t.Errorf("with info: %q %q %v %v", d.address(), d.title(), d.isIMAP(), d.kind())
	}
}

// Logging in again to a signed-out account takes its place; it never appears twice.
func TestAdoptDormant(t *testing.T) {
	secrets.UseMemory()

	t.Run("same login name", func(t *testing.T) {
		a := &App{cfg: config.Config{Accounts: []string{"alice", "bob"}, ActiveAccount: "alice"}}
		a.markDormant(&dormant{id: "alice", reason: reasonSessionEnded})
		a.adoptDormant(loginAcc{user: "Alice", id: "u1"})
		if len(a.dormant) != 0 {
			t.Error("the account is still signed out")
		}
		if got := strings.Join(a.cfg.Accounts, ","); got != "alice,bob" {
			t.Errorf("accounts = %s", got)
		}
	})

	t.Run("another login name of the same user takes the place", func(t *testing.T) {
		a := &App{cfg: config.Config{
			Accounts: []string{"bob", "alice", "carol"}, ActiveAccount: "alice",
			AccountInfo: map[string]config.AccountInfo{"alice": {Kind: "proton", UserID: "u1"}},
		}}
		secrets.SaveProtonSession(secrets.ProtonSession{Username: "alice", UID: "x", RefreshToken: "old"})
		a.markDormant(&dormant{id: "alice", info: a.cfg.AccountInfo["alice"], reason: reasonNotInKeyring})

		a.adoptDormant(loginAcc{user: "alice@proton.me", id: "u1"})

		if got := strings.Join(a.cfg.Accounts, ","); got != "bob,alice@proton.me,carol" {
			t.Errorf("accounts = %s (the new name must keep the old place)", got)
		}
		if a.cfg.ActiveAccount != "alice@proton.me" {
			t.Errorf("active account = %q", a.cfg.ActiveAccount)
		}
		if _, ok := a.cfg.AccountInfo["alice"]; ok {
			t.Error("the info of the old name is still there")
		}
		if s, _ := secrets.LoadProtonSession("alice"); s != nil {
			t.Error("the saved login of the old name is still in the keyring")
		}
		if len(a.dormant) != 0 {
			t.Error("the account is still signed out")
		}
	})

	t.Run("the new name is already in the list", func(t *testing.T) {
		a := &App{cfg: config.Config{Accounts: []string{"alice", "alice@proton.me"}}}
		a.markDormant(&dormant{id: "alice", info: config.AccountInfo{UserID: "u1"}, reason: reasonSessionEnded})
		a.adoptDormant(loginAcc{user: "alice@proton.me", id: "u1"})
		if got := strings.Join(a.cfg.Accounts, ","); got != "alice@proton.me" {
			t.Errorf("accounts = %s", got)
		}
	})

	t.Run("a different account is left alone", func(t *testing.T) {
		a := &App{cfg: config.Config{Accounts: []string{"alice", "bob"}}}
		a.markDormant(&dormant{id: "alice", info: config.AccountInfo{UserID: "u1"}, reason: reasonSessionEnded})
		a.adoptDormant(loginAcc{user: "bob", id: "u2"})
		if len(a.dormant) != 1 || strings.Join(a.cfg.Accounts, ",") != "alice,bob" {
			t.Errorf("signed out: %s, accounts: %v", ids(a.dormant), a.cfg.Accounts)
		}
	})
}

func TestKeyringLooksReplaced(t *testing.T) {
	missing := func(id string) *dormant { return &dormant{id: id, reason: reasonNotInKeyring} }
	tests := []struct {
		name     string
		accounts int
		dormant  []*dormant
		want     bool
	}{
		{"two accounts, none has a login", 2, []*dormant{missing("a"), missing("b")}, true},
		{"three accounts, none has a login", 3, []*dormant{missing("a"), missing("b"), missing("c")}, true},
		{"one account alone is just that account", 1, []*dormant{missing("a")}, false},
		{"one account still open", 2, []*dormant{missing("a")}, false},
		{"another reason among them", 2, []*dormant{missing("a"), {id: "b", reason: reasonUnreachable}}, false},
		{"session ended is not a replaced keyring", 2, []*dormant{missing("a"), {id: "b", reason: reasonSessionEnded}}, false},
		{"nothing signed out", 2, nil, false},
	}
	for _, tt := range tests {
		if got := keyringLooksReplaced(tt.accounts, tt.dormant); got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestReasons(t *testing.T) {
	login := []reason{reasonNotInKeyring, reasonSessionEnded, reasonKeysLocked, reasonPasswordMissing, reasonPasswordRejected, reasonCertUntrusted}
	wait := []reason{reasonUnreachable, reasonKeyringUnavailable, reasonOther}
	for _, r := range login {
		if !r.needsLogin() || r.retryable() {
			t.Errorf("%s: only the user can fix it", r)
		}
	}
	for _, r := range wait {
		if r.needsLogin() || !r.retryable() {
			t.Errorf("%s: may fix itself", r)
		}
	}
	// An error nobody understands is not retried for ever.
	d := &dormant{reason: reasonOther}
	for i := 0; i < maxOtherRetries; i++ {
		if !d.canRetry() {
			t.Fatalf("attempt %d: should still retry", i)
		}
		d.attempts++
	}
	if d.canRetry() {
		t.Error("retries without end")
	}
	if u := (&dormant{reason: reasonUnreachable, attempts: 99}); !u.canRetry() {
		t.Error("an unreachable server is retried as long as Klient runs")
	}
	// Every reason has a name for the log.
	for r := reasonNotInKeyring; r <= reasonOther; r++ {
		if r.String() == "" {
			t.Errorf("reason %d has no name", r)
		}
	}
}

func TestImapReason(t *testing.T) {
	if got := imapReason(fmt.Errorf("%w (AUTHENTICATIONFAILED)", imapmail.ErrAuth)); got != reasonPasswordRejected {
		t.Errorf("rejected password: %s", got)
	}
	if got := imapReason(errors.New("something else")); got != reasonOther {
		t.Errorf("unknown error: %s", got)
	}
}

// The banner says the right thing for one account, for several, and after a
// change of the secret manager.
func TestSignedOutBanner(t *testing.T) {
	a := &App{cfg: config.Config{Accounts: []string{"alice@proton.me", "bob@proton.me"}}}
	if text, _ := a.signedOutBanner(); text != "" {
		t.Errorf("banner without signed-out accounts: %q", text)
	}

	a.markDormant(&dormant{id: "alice@proton.me", reason: reasonSessionEnded})
	text, button := a.signedOutBanner()
	if !strings.Contains(text, "alice@proton.me") || !strings.Contains(text, "signed out") || button != "Log In" {
		t.Errorf("one account: %q / %q", text, button)
	}

	a.markDormant(&dormant{id: "alice@proton.me", reason: reasonUnreachable})
	text, button = a.signedOutBanner()
	if !strings.Contains(text, "cannot connect") || button != "Try Again" {
		t.Errorf("unreachable: %q / %q", text, button)
	}

	a.markDormant(&dormant{id: "bob@proton.me", reason: reasonSessionEnded})
	text, _ = a.signedOutBanner()
	if !strings.Contains(text, "2 accounts") {
		t.Errorf("two accounts: %q", text)
	}

	a.keyringReplaced = true
	text, _ = a.signedOutBanner()
	if !strings.Contains(text, "secret manager") {
		t.Errorf("replaced keyring: %q", text)
	}
	// ... and the message of each account says so too, once.
	if m := a.dormantMessage(&dormant{reason: reasonNotInKeyring}); !strings.Contains(m, "none of your accounts") {
		t.Errorf("message after a replaced keyring: %q", m)
	}
	a.keyringReplaced = false
	if m := a.dormantMessage(&dormant{reason: reasonNotInKeyring}); strings.Contains(m, "none of your accounts") {
		t.Errorf("message for one account: %q", m)
	}
}

func TestRowStatus(t *testing.T) {
	for r, want := range map[reason]string{
		reasonNotInKeyring:       "Signed out",
		reasonSessionEnded:       "Signed out",
		reasonPasswordRejected:   "Signed out",
		reasonKeyringUnavailable: "Keyring not available",
		reasonUnreachable:        "Cannot connect",
	} {
		if got := rowStatus(&dormant{reason: r}); !strings.HasPrefix(got, want) {
			t.Errorf("%s: %q does not start with %q", r, got, want)
		}
	}
}

func TestForgetDormantProton(t *testing.T) {
	secrets.UseMemory()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	a := &App{cfg: config.Config{
		Accounts:      []string{"bob", "alice"},
		ActiveAccount: "alice",
		AccountInfo:   map[string]config.AccountInfo{"alice": {Kind: "proton", UserID: "u1"}, "bob": {Kind: "proton"}},
		HiddenFolders: map[string][]string{"alice": {"x"}, "bob": {"y"}},
	}}
	if err := secrets.SaveProtonSession(secrets.ProtonSession{Username: "alice", UserID: "u1", UID: "uid", RefreshToken: "refresh"}); err != nil {
		t.Fatal(err)
	}
	key, created, _ := secrets.NewCacheKey("u1")
	c, err := cache.OpenOrReset(protonmail.CacheFile("u1"), key, created)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	d := &dormant{id: "alice", info: a.cfg.AccountInfo["alice"], reason: reasonSessionEnded}
	a.markDormant(d)

	sess, err := a.forgetDormant(d)
	if err != nil {
		t.Fatal(err)
	}
	// The session is handed back so the server can be told, after the local
	// copy is gone.
	if sess == nil || sess.RefreshToken != "refresh" || sess.UID != "uid" {
		t.Errorf("session for the server: %+v", sess)
	}
	if got := strings.Join(a.cfg.Accounts, ","); got != "bob" {
		t.Errorf("accounts = %s", got)
	}
	if _, ok := a.cfg.AccountInfo["alice"]; ok {
		t.Error("account info is still there")
	}
	if _, ok := a.cfg.HiddenFolders["alice"]; ok || len(a.cfg.HiddenFolders["bob"]) != 1 {
		t.Errorf("hidden folders: %v", a.cfg.HiddenFolders)
	}
	if a.cfg.ActiveAccount != "" {
		t.Errorf("active account = %q", a.cfg.ActiveAccount)
	}
	if len(a.dormant) != 0 {
		t.Error("still listed as signed out")
	}
	if s, _ := secrets.LoadProtonSession("alice"); s != nil {
		t.Error("the saved login is still in the keyring")
	}
	if _, err := os.Stat(protonmail.CacheFile("u1")); err == nil {
		t.Error("the cache file is still there")
	}
	if _, ok := secrets.ExistingCacheKey("u1"); ok {
		t.Error("the cache key is still in the keyring")
	}
}

// The user ID can be missing in the config (the account was last open before it
// was recorded); the saved login has it.
func TestForgetDormantFindsUserIDInSession(t *testing.T) {
	secrets.UseMemory()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	a := &App{cfg: config.Config{Accounts: []string{"alice"}}}
	secrets.SaveProtonSession(secrets.ProtonSession{Username: "alice", UserID: "u7", UID: "uid", RefreshToken: "r"})
	key, created, _ := secrets.NewCacheKey("u7")
	c, _ := cache.OpenOrReset(protonmail.CacheFile("u7"), key, created)
	c.Close()

	if _, err := a.forgetDormant(&dormant{id: "alice", reason: reasonSessionEnded}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(protonmail.CacheFile("u7")); err == nil {
		t.Error("the cache of the user in the saved login was not removed")
	}
}

func TestForgetDormantIMAP(t *testing.T) {
	secrets.UseMemory()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	set := config.MailServer{Kind: "gmail", Email: "carol@example.org"}
	id := set.ID()
	a := &App{cfg: config.Config{Accounts: []string{"alice", id}, MailServers: []config.MailServer{set, {Email: "dave@example.org"}}}}
	secrets.SaveMailPassword(id, "pw")
	key, created, _ := secrets.NewCacheKey(id)
	c, _ := cache.OpenOrReset(imapmail.CacheFile(id), key, created)
	c.Close()

	sess, err := a.forgetDormant(&dormant{id: id, reason: reasonPasswordRejected})
	if err != nil {
		t.Fatal(err)
	}
	if sess != nil {
		t.Error("an IMAP account has no server session to end")
	}
	if len(a.cfg.MailServers) != 1 || a.cfg.MailServers[0].Email != "dave@example.org" {
		t.Errorf("servers = %+v", a.cfg.MailServers)
	}
	if got := strings.Join(a.cfg.Accounts, ","); got != "alice" {
		t.Errorf("accounts = %s", got)
	}
	if pw, _ := secrets.LoadMailPassword(id); pw != "" {
		t.Error("the password is still in the keyring")
	}
	if _, err := os.Stat(imapmail.CacheFile(id)); err == nil {
		t.Error("the cache file is still there")
	}
}

// The remove dialog tells how many messages would be lost with the account.
func TestUnsentCount(t *testing.T) {
	secrets.UseMemory()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	a := &App{}
	id := "imap:erin@example.org"
	d := &dormant{id: id}

	if n := a.unsentCount(d); n != 0 {
		t.Errorf("no cache: %d", n)
	}

	key, created, _ := secrets.NewCacheKey(id)
	c, err := cache.OpenOrReset(imapmail.CacheFile(id), key, created)
	if err != nil {
		t.Fatal(err)
	}
	if n := a.unsentCount(d); n != 0 {
		t.Errorf("a cache without an outbox: %d", n)
	}
	c.Set(outboxKey, []map[string]string{{"subject": "a"}, {"subject": "b"}})
	c.Close()
	if n := a.unsentCount(d); n != 2 {
		t.Errorf("two waiting messages: %d", n)
	}

	// The key is gone (a changed secret manager): it cannot be read, which is
	// told apart from "none".
	secrets.DeleteCacheKey(id)
	if n := a.unsentCount(d); n != -1 {
		t.Errorf("cache without its key: %d", n)
	}

	// A Proton account whose user ID is unknown cannot be looked up.
	if n := a.unsentCount(&dormant{id: "alice"}); n != -1 {
		t.Errorf("Proton account without a user ID: %d", n)
	}
}
