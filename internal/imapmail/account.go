// Package imapmail is the IMAP/SMTP implementation of mailbox.Account, used
// for Seznam, Gmail (app password) and any other standard mail service.
package imapmail

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ProtonMail/go-proton-api"
	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-message/charset"

	"github.com/Imbecile6197/klient/internal/cache"
	"github.com/Imbecile6197/klient/internal/config"
	"github.com/Imbecile6197/klient/internal/i18n"
	"github.com/Imbecile6197/klient/internal/mailbox"
	"github.com/Imbecile6197/klient/internal/pgp"
	"github.com/Imbecile6197/klient/internal/protonmail"
	"github.com/Imbecile6197/klient/internal/secrets"
)

var _ mailbox.Account = (*Account)(nil)

// ErrAuth means the server rejected the login (wrong or revoked password).
var ErrAuth = errors.New(i18n.T("the server rejected the login – check the password"))

// Account is one IMAP/SMTP account.
type Account struct {
	set      config.MailServer
	password string
	pins     sync.Mutex // guards set.TrustedCerts

	mu   sync.Mutex // guards the command connection (network operations)
	busy busyInfo   // what holds mu, for the log when something waits long
	c    *imapclient.Client

	// A second command connection for background work (spam checks, the
	// offline cache, quota, unread counts): Gmail sometimes takes 10 s and
	// more to answer, and opening a message waited behind that.
	unread    unreadState
	measuring atomic.Bool // measureSize is running

	bgMu   sync.Mutex
	bgBusy busyInfo
	bgC    *imapclient.Client

	// The connections in use, for Close: it cuts them off instead of
	// waiting for an operation that the server is slow to answer.
	live, bgLive atomic.Pointer[imapclient.Client]

	// Folder list and quota: read by the UI thread, so under their own lock
	// that is never held during network operations.
	meta      sync.RWMutex
	roles     map[string]string // system folder ID -> mailbox name
	userBoxes []protonmail.UserLabel
	delim     rune
	quota     protonmail.StorageInfo

	cache   *cache.Cache
	offline bool
	deauth  func()
	lim     limits
	hooks   planHooks
	localMu sync.Mutex // guards changes of the plan (localState)
}

var wordDecoder = &mime.WordDecoder{CharsetReader: charset.Reader}

// Test hooks: trusted CAs of a test server, and no keyring/disk cache.
var (
	testRootCAs *x509.CertPool
	noCache     bool
)

func (a *Account) dial() (*imapclient.Client, error) { return a.dialWith(nil) }

// dialWith connects and logs in; handler receives unsolicited server data
// (used by the IDLE connection).
func (a *Account) dialWith(handler *imapclient.UnilateralDataHandler) (*imapclient.Client, error) {
	addr := net.JoinHostPort(a.set.IMAPHost, strconv.Itoa(a.set.IMAPPort))
	opts := &imapclient.Options{
		TLSConfig:             tlsConfig(a.set.IMAPHost, a.set.IMAPPort, a.trusted()),
		WordDecoder:           wordDecoder,
		UnilateralDataHandler: handler,
	}
	lim := a.limits()
	raw, err := (&net.Dialer{Timeout: lim.dial}).Dial("tcp", addr)
	if err != nil {
		return nil, connErr(err)
	}
	conn := newActiveConn(raw)
	// TLS, STARTTLS and the login each wait for the server: all of it must
	// be done in time, or the connection is given up.
	var c *imapclient.Client
	err = within(lim.dial, func() { raw.Close() }, func() error {
		if a.set.IMAPSecurity == "starttls" {
			var err error
			c, err = imapclient.NewStartTLS(conn, opts)
			return err
		}
		cfg := opts.TLSConfig.Clone()
		if cfg.NextProtos == nil {
			cfg.NextProtos = []string{"imap"}
		}
		tc := tls.Client(conn, cfg)
		if err := tc.Handshake(); err != nil {
			return err
		}
		c = imapclient.New(tc, opts)
		return nil
	})
	if errors.Is(err, errNoAnswer) {
		raw.Close()
		return nil, &netErr{err}
	}
	if err != nil {
		raw.Close()
		return nil, connErr(err)
	}
	err = within(lim.dial, func() { c.Close() }, func() error { return c.Login(a.set.Username, a.password).Wait() })
	if err != nil {
		c.Close()
		var ie *imap.Error
		if errors.As(err, &ie) && (ie.Code == imap.ResponseCodeAuthenticationFailed || ie.Code == imap.ResponseCodeAuthorizationFailed || ie.Type == imap.StatusResponseTypeNo) {
			return nil, fmt.Errorf("%w (%s)", ErrAuth, ie.Text)
		}
		return nil, &netErr{err}
	}
	track(c, conn)
	return c, nil
}

// netErr marks connection problems (offline) as opposed to server answers.
type netErr struct{ err error }

func (e *netErr) Error() string { return i18n.T("server unavailable: ") + e.err.Error() }
func (e *netErr) Unwrap() error { return e.err }

// connErr wraps a connection failure: an untrusted certificate is reported
// as such, anything else means the server is unreachable (offline).
func connErr(err error) error {
	var ce *CertError
	if errors.As(err, &ce) {
		return ce
	}
	return &netErr{err}
}

// IsOffline reports whether err means the server was unreachable.
func IsOffline(err error) bool {
	var ne *netErr
	return errors.As(err, &ne)
}

// Open logs in, reads the folder list and opens the offline cache. Without
// network it starts from the cache if possible.
func Open(ctx context.Context, set config.MailServer, password string) (*Account, error) {
	a := &Account{set: set, password: password, lim: defaultLimits}
	a.openCache()
	c, err := a.dial()
	if err != nil {
		if IsOffline(err) && a.cache != nil {
			a.offline = true
			a.roles = map[string]string{protonmail.InboxID: "INBOX"}
			var saved map[string]string
			if a.cache.Get("imap-roles", &saved) {
				a.roles = saved
			}
			a.cache.Get("imap-folders", &a.userBoxes)
			return a, nil
		}
		return nil, err
	}
	a.c = c
	a.live.Store(c)
	if err := progressing(c, a.limits().quiet, a.loadFolders); err != nil {
		c.Close()
		return nil, err
	}
	a.refreshQuota(c)
	return a, nil
}

// Test checks the IMAP login (for the account wizard).
func Test(ctx context.Context, set config.MailServer, password string) error {
	a := &Account{set: set, password: password, lim: defaultLimits}
	c, err := a.dial()
	if err != nil {
		return err
	}
	c.Logout().Wait()
	return nil
}

func (a *Account) openCache() {
	if noCache {
		return
	}
	key, err := secrets.CacheKey(a.UserID())
	if err != nil {
		return
	}
	name := strings.NewReplacer("@", "_at_", ":", "_", "/", "_").Replace(a.UserID())
	if c, err := cache.Open(filepath.Join(config.DataDir(), "cache", name+".db"), key); err == nil {
		a.cache = c
	}
}

func (a *Account) cachePath() string {
	name := strings.NewReplacer("@", "_at_", ":", "_", "/", "_").Replace(a.UserID())
	return filepath.Join(config.DataDir(), "cache", name+".db")
}

// conn returns the command connection, reconnecting if needed. Callers hold a.mu.
func (a *Account) conn() (*imapclient.Client, error) {
	if a.c != nil {
		select {
		case <-a.c.Closed():
			a.c = nil
		default:
			return a.c, nil
		}
	}
	c, err := a.dial()
	if err != nil {
		if errors.Is(err, ErrAuth) && a.deauth != nil {
			go a.deauth()
		}
		return nil, err
	}
	a.c = c
	a.live.Store(c)
	if a.offline {
		a.offline = false
		_ = progressing(c, a.limits().quiet, a.loadFolders)
	}
	return c, nil
}

// with runs f on the command connection, retrying once after a dropped
// connection.
func (a *Account) with(f func(c *imapclient.Client) error) error {
	return a.withFg(context.Background(), f)
}

// withFg is with, but gives up waiting for the connection when ctx ends:
// a message the user has already left does not hold up the next one.
func (a *Account) withFg(ctx context.Context, f func(c *imapclient.Client) error) error {
	asked := time.Now()
	if err := lockCtx(ctx, &a.mu); err != nil {
		return err
	}
	defer a.mu.Unlock()
	a.busy.took(a.set.Email, asked)
	defer a.busy.released(a.set.Email)
	for try := 0; ; try++ {
		c, err := a.conn()
		if err != nil {
			return err
		}
		err = progressing(c, a.limits().quiet, func() error { return f(c) })
		if err == nil || try > 0 {
			return err
		}
		select {
		case <-c.Closed():
			a.c = nil // dropped: reconnect and retry
		default:
			return err
		}
	}
}

// withCtx runs f on the background connection for work marked with
// mailbox.Background, else like with.
func (a *Account) withCtx(ctx context.Context, f func(c *imapclient.Client) error) error {
	if mailbox.IsBackground(ctx) {
		return a.withBg(f)
	}
	return a.withFg(ctx, f)
}

// lockCtx locks mu, or returns ctx's error if ctx ends first. A lock that
// arrives after giving up is released at once.
func lockCtx(ctx context.Context, mu *sync.Mutex) error {
	if ctx.Done() == nil {
		mu.Lock()
		return nil
	}
	if mu.TryLock() {
		return nil
	}
	got := make(chan struct{})
	go func() {
		mu.Lock()
		close(got)
	}()
	select {
	case <-got:
		return nil
	case <-ctx.Done():
		go func() {
			<-got
			mu.Unlock()
		}()
		return ctx.Err()
	}
}

// withBg runs f on the background connection, retrying once after a
// dropped connection.
func (a *Account) withBg(f func(c *imapclient.Client) error) error {
	asked := time.Now()
	a.bgMu.Lock()
	defer a.bgMu.Unlock()
	a.bgBusy.took(a.set.Email, asked)
	defer a.bgBusy.released(a.set.Email)
	for try := 0; ; try++ {
		c, err := a.bgConn()
		if err != nil {
			return err
		}
		err = progressing(c, a.limits().quiet, func() error { return f(c) })
		if err == nil || try > 0 {
			return err
		}
		select {
		case <-c.Closed():
			a.bgC = nil
		default:
			return err
		}
	}
}

func (a *Account) bgConn() (*imapclient.Client, error) {
	if a.bgC != nil {
		select {
		case <-a.bgC.Closed():
			a.bgC = nil
		default:
			return a.bgC, nil
		}
	}
	c, err := a.dial()
	if err != nil {
		if errors.Is(err, ErrAuth) && a.deauth != nil {
			go a.deauth()
		}
		return nil, err
	}
	a.bgC = c
	a.bgLive.Store(c)
	return c, nil
}

// ---- Folders -------------------------------------------------------------------

var roleAttrs = map[imap.MailboxAttr]string{
	imap.MailboxAttrSent:    protonmail.SentID,
	imap.MailboxAttrDrafts:  protonmail.DraftsID,
	imap.MailboxAttrTrash:   protonmail.TrashID,
	imap.MailboxAttrJunk:    protonmail.SpamID,
	imap.MailboxAttrArchive: protonmail.ArchiveID,
	imap.MailboxAttrAll:     protonmail.AllMailID,
	imap.MailboxAttrFlagged: protonmail.StarredID, // Gmail's "Starred"
}

// Names used by servers without SPECIAL-USE (lower case, last path part).
var roleNames = map[string]string{
	"sent": protonmail.SentID, "sent items": protonmail.SentID, "sent messages": protonmail.SentID,
	"sent mail": protonmail.SentID, "odeslané": protonmail.SentID, "odeslana posta": protonmail.SentID, "odeslaná pošta": protonmail.SentID,
	"drafts": protonmail.DraftsID, "koncepty": protonmail.DraftsID, "rozepsané": protonmail.DraftsID,
	"trash": protonmail.TrashID, "deleted": protonmail.TrashID, "deleted items": protonmail.TrashID,
	"deleted messages": protonmail.TrashID, "koš": protonmail.TrashID, "kos": protonmail.TrashID,
	"spam": protonmail.SpamID, "junk": protonmail.SpamID, "junk e-mail": protonmail.SpamID, "nevyžádaná pošta": protonmail.SpamID,
	"archive": protonmail.ArchiveID, "archiv": protonmail.ArchiveID,
	"all mail": protonmail.AllMailID, "všechny zprávy": protonmail.AllMailID,
	"starred": protonmail.StarredID, "s hvězdičkou": protonmail.StarredID,
	// Folders Klient creates for local snooze and scheduled sending, in every
	// language of the interface.
	"odložené": protonmail.SnoozedID, "snoozed": protonmail.SnoozedID, "zurückgestellt": protonmail.SnoozedID,
	"naplánované": protonmail.ScheduledID, "scheduled": protonmail.ScheduledID, "geplant": protonmail.ScheduledID,
}

// loadFolders maps mailboxes to Klient's system folders. Callers hold a.mu
// (or it runs during Open).
func (a *Account) loadFolders() error {
	list, err := a.c.List("", "*", &imap.ListOptions{ReturnSpecialUse: a.c.Caps().Has(imap.CapSpecialUse)}).Collect()
	if err != nil {
		return err
	}
	roles := map[string]string{protonmail.InboxID: "INBOX"}
	byName := map[string]string{}
	holdsMail := map[string]bool{} // mailboxes that can be opened
	for _, l := range list {
		holdsMail[l.Mailbox] = true
		for _, attr := range l.Attrs {
			if attr == imap.MailboxAttrNoSelect || attr == imap.MailboxAttrNonExistent {
				holdsMail[l.Mailbox] = false
			}
		}
	}
	display := func(l *imap.ListData) string {
		name := l.Mailbox
		if l.Delim != 0 {
			name = strings.ReplaceAll(name, string(l.Delim), "/")
		}
		return strings.TrimPrefix(name, "INBOX/")
	}
	delims := map[string]*imap.ListData{}
	var users []protonmail.UserLabel
	for _, l := range list {
		if l.Delim != 0 {
			a.meta.Lock()
			a.delim = l.Delim
			a.meta.Unlock()
		}
		noSelect := false
		role := ""
		for _, attr := range l.Attrs {
			if attr == imap.MailboxAttrNoSelect || attr == imap.MailboxAttrNonExistent {
				noSelect = true
			}
			if attr == imap.MailboxAttrImportant && a.gmail() {
				noSelect = true // Gmail's "Important" duplicates the inbox
			}
			if r, ok := roleAttrs[attr]; ok {
				role = r
			}
		}
		if noSelect {
			continue
		}
		if strings.EqualFold(l.Mailbox, "INBOX") {
			continue
		}
		if role != "" {
			if _, taken := roles[role]; !taken {
				roles[role] = l.Mailbox
				continue
			}
		}
		// A folder inside one of the user's own folders ("Clients/Archive")
		// is the user's too, whatever its name. Inside INBOX or a mere
		// prefix that holds no mail it can be a system folder.
		last, own := l.Mailbox, false
		if l.Delim != 0 {
			if i := strings.LastIndex(last, string(l.Delim)); i >= 0 {
				parent := last[:i]
				own = holdsMail[parent] && !strings.EqualFold(parent, "INBOX")
				last = last[i+len(string(l.Delim)):]
			}
		}
		if r, ok := roleNames[strings.ToLower(last)]; ok && !own {
			// A second folder for the same purpose stays visible as the
			// user's own: it may hold mail.
			if _, taken := byName[r]; !taken {
				byName[r] = l.Mailbox
				delims[l.Mailbox] = l
				continue
			}
		}
		users = append(users, a.userBox(l.Mailbox, display(l)))
	}
	for r, name := range byName {
		if _, ok := roles[r]; !ok {
			roles[r] = name
		} else {
			users = append(users, a.userBox(name, display(delims[name])))
		}
	}
	sort.Slice(users, func(i, j int) bool { return strings.ToLower(users[i].Name) < strings.ToLower(users[j].Name) })
	a.meta.Lock()
	a.roles, a.userBoxes = roles, users
	a.meta.Unlock()
	if a.cache != nil {
		_ = a.cache.Set("imap-roles", roles)
		_ = a.cache.Set("imap-folders", users)
	}
	return nil
}

func (a *Account) gmail() bool { return a.set.Kind == "gmail" }

// Gmail label colours (Gmail does not tell them over IMAP).
var labelPalette = []string{"#e66100", "#3584e4", "#2ec27e", "#9141ac", "#c64600", "#1c71d8", "#26a269", "#a51d2d", "#986a44", "#613583"}

// userBox describes a user mailbox: a folder, or on Gmail a label.
func (a *Account) userBox(mailbox, name string) protonmail.UserLabel {
	if !a.gmail() {
		return protonmail.UserLabel{ID: folderID(mailbox), Name: name, Folder: true}
	}
	h := 0
	for _, r := range mailbox {
		h = h*31 + int(r)
	}
	if h < 0 {
		h = -h
	}
	return protonmail.UserLabel{ID: folderID(mailbox), Name: name, Color: labelPalette[h%len(labelPalette)]}
}

func folderID(mailbox string) string {
	return "f." + base64.RawURLEncoding.EncodeToString([]byte(mailbox))
}

// mailboxOf returns the IMAP mailbox of a folder ID.
func (a *Account) mailboxOf(id string) (string, error) {
	if strings.HasPrefix(id, "f.") {
		b, err := base64.RawURLEncoding.DecodeString(id[2:])
		return string(b), err
	}
	a.meta.RLock()
	defer a.meta.RUnlock()
	if name, ok := a.roles[id]; ok {
		return name, nil
	}
	switch {
	case id == protonmail.StarredID:
		return "INBOX", nil // flagged messages of the inbox
	case id == protonmail.ArchiveID && a.gmail() && a.roles[protonmail.AllMailID] != "":
		// Gmail archives by removing the Inbox label: moving to All Mail.
		return a.roles[protonmail.AllMailID], nil
	}
	return "", fmt.Errorf(i18n.T("folder %s does not exist on the server"), protonmail.FolderByID(id).Name)
}

// folderOf is the folder ID of a mailbox.
func (a *Account) folderOf(mailbox string) string {
	a.meta.RLock()
	defer a.meta.RUnlock()
	for id, name := range a.roles {
		if name == mailbox {
			return id
		}
	}
	return folderID(mailbox)
}

func (a *Account) HasFolder(id string) bool {
	a.meta.RLock()
	defer a.meta.RUnlock()
	switch id {
	case protonmail.InboxID, protonmail.StarredID:
		return true
	}
	_, ok := a.roles[id]
	return ok
}

// HasFolderRole reports a system folder backed by its own mailbox.
func (a *Account) HasFolderRole(id string) bool {
	a.meta.RLock()
	defer a.meta.RUnlock()
	_, ok := a.roles[id]
	return ok
}

func (a *Account) UserLabels(ctx context.Context) ([]protonmail.UserLabel, error) {
	a.meta.RLock()
	defer a.meta.RUnlock()
	return append([]protonmail.UserLabel{}, a.userBoxes...), nil
}

// ---- Message IDs -------------------------------------------------------------

// A message ID is "<mailbox base64>.<uidvalidity>.<uid>": stable while the
// message stays in its mailbox (moving it gives it a new UID).
func makeID(mailbox string, uidValidity uint32, uid imap.UID) string {
	return base64.RawURLEncoding.EncodeToString([]byte(mailbox)) + "." +
		strconv.FormatUint(uint64(uidValidity), 10) + "." + strconv.FormatUint(uint64(uid), 10)
}

type msgRef struct {
	mailbox     string
	uidValidity uint32
	uid         imap.UID
}

func parseID(id string) (msgRef, error) {
	parts := strings.Split(id, ".")
	if len(parts) != 3 {
		return msgRef{}, errors.New(i18n.T("invalid message ID"))
	}
	mb, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return msgRef{}, err
	}
	v, err1 := strconv.ParseUint(parts[1], 10, 32)
	u, err2 := strconv.ParseUint(parts[2], 10, 32)
	if err1 != nil || err2 != nil {
		return msgRef{}, errors.New(i18n.T("invalid message ID"))
	}
	return msgRef{string(mb), uint32(v), imap.UID(u)}, nil
}

// boxRef is a mailbox as it was when the message IDs were made.
type boxRef struct {
	mailbox     string
	uidValidity uint32
}

// selectBox opens a mailbox to change messages in it. When the mailbox was
// made anew meanwhile, its UIDs belong to other messages: that is an error.
func selectBox(c *imapclient.Client, box boxRef) error {
	sel, err := c.Select(box.mailbox, nil).Wait()
	if err != nil {
		return err
	}
	if sel.UIDValidity != box.uidValidity {
		return errors.New(i18n.T("the message is no longer on the server (the folder has changed); refresh the list"))
	}
	return nil
}

// groupIDs sorts message IDs by mailbox.
func groupIDs(ids []string) (map[boxRef][]imap.UID, error) {
	out := map[boxRef][]imap.UID{}
	for _, id := range ids {
		r, err := parseID(id)
		if err != nil {
			return nil, err
		}
		box := boxRef{r.mailbox, r.uidValidity}
		out[box] = append(out[box], r.uid)
	}
	return out, nil
}

// ---- Identity and lifecycle ----------------------------------------------------

func (a *Account) Kind() mailbox.Kind {
	switch a.set.Kind {
	case "seznam":
		return mailbox.KindSeznam
	case "gmail":
		return mailbox.KindGmail
	}
	return mailbox.KindIMAP
}

func (a *Account) Caps() mailbox.Caps {
	// E2E (PGP) once the user has a key for this address.
	return mailbox.Caps{FullTextSearch: true, LocalSnooze: true, LocalSchedule: true, E2E: pgp.HasOwnKey(a.set.Email), Labels: a.gmail()}
}

func (a *Account) Settings() config.MailServer {
	a.pins.Lock()
	defer a.pins.Unlock()
	return a.set
}
func (a *Account) Username() string { return a.set.ID() }
func (a *Account) UserID() string   { return a.set.ID() }
func (a *Account) Email() string    { return a.set.Email }

func (a *Account) DisplayName() string {
	if a.set.Name != "" {
		return a.set.Name
	}
	return a.set.Email
}

func (a *Account) SendAddresses() []proton.Address {
	return []proton.Address{{
		ID: "0", Email: a.set.Email, DisplayName: a.set.Name,
		Send: true, Receive: true, Status: proton.AddressStatusEnabled,
	}}
}

func (a *Account) IsOwnAddress(addr string) bool {
	return strings.EqualFold(strings.TrimSpace(addr), a.set.Email)
}

func (a *Account) OnDeauth(f func())    { a.deauth = f }
func (a *Account) StartedOffline() bool { return a.offline }
func (a *Account) Cache() *cache.Cache  { return a.cache }

func (a *Account) Close() {
	// An operation the server is slow to answer must not keep Klient from
	// quitting: after a short wait its connection is cut off, which ends it.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		closeLane(&a.bgMu, &a.bgC, &a.bgLive)
	}()
	closeLane(&a.mu, &a.c, &a.live)
	wg.Wait()
	if a.cache != nil {
		a.cache.Close()
	}
}

// Logout forgets the account on this computer: password, cache and its key.
func closeLane(mu *sync.Mutex, c **imapclient.Client, live *atomic.Pointer[imapclient.Client]) {
	locked := make(chan struct{})
	go func() {
		mu.Lock()
		close(locked)
	}()
	select {
	case <-locked:
	case <-time.After(2 * time.Second):
		if l := live.Load(); l != nil {
			l.Close()
		}
		<-locked
	}
	if *c != nil {
		_ = answered(*c, 2*time.Second, func() error { return (*c).Logout().Wait() })
		(*c).Close()
		*c = nil
	}
	mu.Unlock()
}

func (a *Account) Logout(ctx context.Context) error {
	a.Close()
	err := secrets.SaveMailPassword(a.set.ID(), "")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(a.cachePath() + suffix)
	}
	secrets.DeleteCacheKey(a.UserID())
	return err
}

// ---- Listing ---------------------------------------------------------------------

var fetchMeta = &imap.FetchOptions{
	Envelope: true, Flags: true, InternalDate: true, RFC822Size: true, UID: true,
	BodyStructure: &imap.FetchItemBodyStructure{Extended: true},
	// References is not part of the envelope; it is needed for threads.
	BodySection: []*imap.FetchItemBodySection{{Specifier: imap.PartSpecifierHeader, HeaderFields: []string{"References"}, Peek: true}},
}

func addrList(in []imap.Address) []*mail.Address {
	out := []*mail.Address{}
	for _, ad := range in {
		if e := ad.Addr(); e != "" {
			out = append(out, &mail.Address{Name: ad.Name, Address: e})
		}
	}
	return out
}

func countAttachments(bs imap.BodyStructure) int {
	n := 0
	mp, ok := bs.(*imap.BodyStructureMultiPart)
	if !ok {
		return 0
	}
	mp.Walk(func(path []int, part imap.BodyStructure) bool {
		sp, ok := part.(*imap.BodyStructureSinglePart)
		if !ok {
			return true
		}
		if d := sp.Disposition(); d != nil && strings.EqualFold(d.Value, "attachment") {
			n++
		} else if sp.Filename() != "" && !strings.EqualFold(sp.Type, "text") {
			n++
		}
		return true
	})
	return n
}

// summary converts FETCH data of a message in mailbox to Klient's summary.
func (a *Account) summary(mailbox string, uidValidity uint32, m *imapclient.FetchMessageBuffer) protonmail.Summary {
	folder := a.folderOf(mailbox)
	s := protonmail.Summary{
		ID: makeID(mailbox, uidValidity, m.UID), AddressID: "0",
		LabelIDs: []string{folder}, Size: int(m.RFC822Size),
		NumAttachments: countAttachments(m.BodyStructure),
		Unread:         true,
	}
	if env := m.Envelope; env != nil {
		s.Subject = env.Subject
		s.ExternalID = strings.Trim(env.MessageID, "<>")
		if from := addrList(env.From); len(from) > 0 {
			s.Sender = from[0]
		}
		s.ToList, s.CCList, s.BCCList = addrList(env.To), addrList(env.Cc), addrList(env.Bcc)
		s.ReplyTos = addrList(env.ReplyTo)
		if !env.Date.IsZero() {
			s.Time = env.Date.Unix()
		}
	}
	if s.Time == 0 {
		s.Time = m.InternalDate.Unix()
	}
	var refs string
	for _, sec := range m.BodySection {
		refs += headerValue(headerBlock(sec.Bytes), "References")
	}
	var inReplyTo []string
	if m.Envelope != nil {
		inReplyTo = m.Envelope.InReplyTo
	}
	s.ConversationID = conversationID(refs, inReplyTo, s.ExternalID)
	a.applyGmail(&s, m)
	draft := false
	for _, f := range m.Flags {
		switch f {
		case imap.FlagSeen:
			s.Unread = false
		case imap.FlagFlagged:
			s.LabelIDs = append(s.LabelIDs, protonmail.StarredID)
		case imap.FlagDraft:
			draft = true
		}
	}
	switch {
	case folder == protonmail.ScheduledID:
		s.Flags = proton.MessageFlagSent // waits for its time, not a draft
	case folder == protonmail.DraftsID || draft:
		s.Flags = 0 // IsDraft
	case folder == protonmail.SentID || (s.Sender != nil && a.IsOwnAddress(s.Sender.Address)):
		s.Flags = proton.MessageFlagSent
	default:
		s.Flags = proton.MessageFlagReceived
	}
	return s
}

// fetchUIDs fetches summaries of the given UIDs of the selected mailbox.
func (a *Account) fetchUIDs(c *imapclient.Client, mailbox string, uidValidity uint32, uids []imap.UID) ([]protonmail.Summary, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	msgs, err := c.Fetch(imap.UIDSetNum(uids...), a.metaOpts(c)).Collect()
	if err != nil {
		return nil, err
	}
	out := make([]protonmail.Summary, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, a.summary(mailbox, uidValidity, m))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time > out[j].Time })
	return out, nil
}

func (a *Account) List(ctx context.Context, folderID string, page, pageSize int) ([]protonmail.Summary, error) {
	var out []protonmail.Summary
	err := a.withCtx(ctx, func(c *imapclient.Client) error {
		mb, err := a.mailboxOf(folderID)
		if err != nil {
			return err
		}
		sel, err := c.Select(mb, nil).Wait()
		if err != nil {
			return err
		}
		if folderID == protonmail.StarredID && !a.HasFolderRole(protonmail.StarredID) {
			res, err := c.UIDSearch(&imap.SearchCriteria{Flag: []imap.Flag{imap.FlagFlagged}}, nil).Wait()
			if err != nil {
				return err
			}
			uids := pageOf(res.AllUIDs(), page, pageSize)
			out, err = a.fetchUIDs(c, mb, sel.UIDValidity, uids)
			return err
		}
		n := int(sel.NumMessages)
		hi := n - page*pageSize
		if hi < 1 {
			return nil
		}
		lo := max(1, hi-pageSize+1)
		var set imap.SeqSet
		set.AddRange(uint32(lo), uint32(hi))
		msgs, err := c.Fetch(set, a.metaOpts(c)).Collect()
		if err != nil {
			return err
		}
		for _, m := range msgs {
			out = append(out, a.summary(mb, sel.UIDValidity, m))
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Time > out[j].Time })
		return nil
	})
	if err != nil {
		if IsOffline(err) && a.cache != nil {
			return a.cache.List(folderID, page, pageSize)
		}
		return nil, err
	}
	if a.cache != nil {
		_ = a.cache.PutMetadata(out...)
	}
	return out, nil
}

// pageOf returns one page of UIDs, newest (highest) first.
func pageOf(uids []imap.UID, page, size int) []imap.UID {
	sort.Slice(uids, func(i, j int) bool { return uids[i] > uids[j] })
	start := page * size
	if start >= len(uids) {
		return nil
	}
	return uids[start:min(len(uids), start+size)]
}

// Search looks for all words in the whole message (the server searches
// bodies too). For "all mail" without a server-side All folder it searches
// the inbox, archive and sent folders.
func (a *Account) Search(ctx context.Context, folderID, query string, maxMessages int) ([]protonmail.Summary, error) {
	words := strings.Fields(query)
	if len(words) == 0 {
		return nil, nil
	}
	folders := []string{folderID}
	if folderID == protonmail.AllMailID && !a.HasFolder(protonmail.AllMailID) {
		folders = []string{protonmail.InboxID, protonmail.ArchiveID, protonmail.SentID}
	}
	var out []protonmail.Summary
	err := a.with(func(c *imapclient.Client) error {
		out = nil // a second try after a dropped connection starts anew
		for _, f := range folders {
			mb, err := a.mailboxOf(f)
			if err != nil {
				continue
			}
			sel, err := c.Select(mb, nil).Wait()
			if err != nil {
				return err
			}
			criteria := &imap.SearchCriteria{Text: words}
			if a.gmExt(c) {
				// Gmail's own search: the same results and syntax
				// (from:, has:attachment, label:…) as on the web.
				criteria = &imap.SearchCriteria{GmailRaw: gmailQuery(query)}
			}
			res, err := c.UIDSearch(criteria, &imap.SearchOptions{}).Wait()
			if err != nil {
				return err
			}
			found, err := a.fetchUIDs(c, mb, sel.UIDValidity, pageOf(res.AllUIDs(), 0, maxMessages))
			if err != nil {
				return err
			}
			out = append(out, found...)
		}
		return nil
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Time > out[j].Time })
	if len(out) > maxMessages {
		out = out[:maxMessages]
	}
	return out, err
}

// ---- Flags and moving ------------------------------------------------------------

func (a *Account) store(ids []string, op imap.StoreFlagsOp, flag imap.Flag) error {
	defer a.forgetUnread()
	groups, err := groupIDs(ids)
	if err != nil {
		return err
	}
	return a.with(func(c *imapclient.Client) error {
		for mb, uids := range groups {
			if err := selectBox(c, mb); err != nil {
				return err
			}
			if err := c.Store(imap.UIDSetNum(uids...), &imap.StoreFlags{Op: op, Silent: true, Flags: []imap.Flag{flag}}, nil).Close(); err != nil {
				return err
			}
		}
		return nil
	})
}

func (a *Account) MarkRead(ctx context.Context, ids ...string) error {
	return a.store(ids, imap.StoreFlagsAdd, imap.FlagSeen)
}

func (a *Account) MarkUnread(ctx context.Context, ids ...string) error {
	return a.store(ids, imap.StoreFlagsDel, imap.FlagSeen)
}

func (a *Account) SetLabel(ctx context.Context, labelID string, on bool, ids ...string) error {
	if labelID != protonmail.StarredID {
		if !strings.HasPrefix(labelID, "f.") {
			return mailbox.ErrUnsupported
		}
		if a.gmail() {
			return a.gmailLabel(ctx, labelID, on, ids)
		}
		if on {
			return a.Move(ctx, labelID, ids...)
		}
		return mailbox.ErrUnsupported
	}
	op := imap.StoreFlagsDel
	if on {
		op = imap.StoreFlagsAdd
	}
	return a.store(ids, op, imap.FlagFlagged)
}

// Move moves messages to a folder (MOVE, or COPY + delete on old servers).
func (a *Account) Move(ctx context.Context, folderID string, ids ...string) error {
	defer a.forgetUnread()
	groups, err := groupIDs(ids)
	if err != nil {
		return err
	}
	err = a.with(func(c *imapclient.Client) error {
		dest, err := a.mailboxOf(folderID)
		if err != nil {
			return err
		}
		for mb, uids := range groups {
			if mb.mailbox == dest {
				continue
			}
			if err := selectBox(c, mb); err != nil {
				return err
			}
			set := imap.UIDSetNum(uids...)
			if c.Caps().Has(imap.CapMove) {
				if _, err := c.Move(set, dest).Wait(); err != nil {
					return err
				}
				continue
			}
			if _, err := c.Copy(set, dest).Wait(); err != nil {
				return err
			}
			if err := a.expungeUIDs(c, set); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && a.cache != nil {
		_ = a.cache.Delete(ids...)
	}
	return err
}

// expungeUIDs deletes messages of the selected mailbox.
func (a *Account) expungeUIDs(c *imapclient.Client, set imap.UIDSet) error {
	if err := c.Store(set, &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}, nil).Close(); err != nil {
		return err
	}
	if c.Caps().Has(imap.CapUIDPlus) {
		return c.UIDExpunge(set).Close()
	}
	return c.Expunge().Close()
}

// deleteIDs removes messages permanently (old drafts).
func (a *Account) deleteIDs(ids ...string) error {
	groups, err := groupIDs(ids)
	if err != nil {
		return err
	}
	return a.with(func(c *imapclient.Client) error {
		for mb, uids := range groups {
			if err := selectBox(c, mb); err != nil {
				return err
			}
			if err := a.expungeUIDs(c, imap.UIDSetNum(uids...)); err != nil {
				return err
			}
		}
		return nil
	})
}

// UnreadCounts returns unread messages of the inbox, system and user folders.
// UnreadCounts asks the server for the unread count of every folder. Several
// parts of the window ask at about the same time: they share one answer,
// and an answer from the last few seconds is reused.
func (a *Account) UnreadCounts(ctx context.Context) (map[string]int, error) {
	a.unread.mu.Lock()
	if a.unread.last != nil && time.Since(a.unread.at) < unreadReuse {
		out := copyCounts(a.unread.last)
		a.unread.mu.Unlock()
		return out, nil
	}
	call := a.unread.running
	if call == nil {
		call = &unreadCall{done: make(chan struct{})}
		a.unread.running = call
		gen := a.unread.gen
		go func() {
			call.out, call.err = a.countUnread()
			a.unread.mu.Lock()
			a.unread.running = nil
			// Not kept if messages changed meanwhile.
			if call.err == nil && gen == a.unread.gen {
				a.unread.last, a.unread.at = call.out, time.Now()
			}
			a.unread.mu.Unlock()
			close(call.done)
		}()
	}
	a.unread.mu.Unlock()
	select {
	case <-call.done:
		return copyCounts(call.out), call.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

const unreadReuse = 5 * time.Second

type unreadCall struct {
	done chan struct{}
	out  map[string]int
	err  error
}

type unreadState struct {
	mu      sync.Mutex
	running *unreadCall
	last    map[string]int
	at      time.Time
	gen     int // bumped by forgetUnread
}

func copyCounts(m map[string]int) map[string]int {
	out := make(map[string]int, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// forgetUnread makes the next UnreadCounts ask the server again (after
// marking messages read or moving them).
func (a *Account) forgetUnread() {
	a.unread.mu.Lock()
	a.unread.last = nil
	a.unread.gen++
	a.unread.mu.Unlock()
}

func (a *Account) countUnread() (map[string]int, error) {
	out := map[string]int{}
	err := a.withBg(func(c *imapclient.Client) error {
		boxes := map[string]string{}
		a.meta.RLock()
		for id, mb := range a.roles {
			boxes[id] = mb
		}
		users := append([]protonmail.UserLabel{}, a.userBoxes...)
		a.meta.RUnlock()
		for i, u := range users {
			if i >= 40 {
				break
			}
			if mb, err := a.mailboxOf(u.ID); err == nil {
				boxes[u.ID] = mb
			}
		}
		if a.gmail() {
			// Counting all mail is Gmail's slowest answer and is not shown.
			delete(boxes, protonmail.AllMailID)
		}
		// All questions at once instead of one round trip per folder.
		var failed error
		cmds := map[string]*imapclient.StatusCommand{}
		for id, mb := range boxes {
			cmds[id] = c.Status(mb, &imap.StatusOptions{NumUnseen: true})
		}
		for id, cmd := range cmds {
			st, err := cmd.Wait()
			if err != nil {
				failed = err
				continue
			}
			if st.NumUnseen != nil {
				out[id] = int(*st.NumUnseen)
			}
		}
		// One folder may refuse; a dropped connection is no answer at all
		// and must not be taken for "nothing unread".
		select {
		case <-c.Closed():
			if failed != nil {
				return failed
			}
		default:
		}
		return nil
	})
	return out, err
}

// ---- Storage ---------------------------------------------------------------------

// refreshQuota reads the mailbox quota (QUOTA extension). Callers hold a.mu or
// run during Open.
func (a *Account) refreshQuota(c *imapclient.Client) {
	if c == nil || !c.Caps().Has(imap.CapQuota) {
		return
	}
	qs, err := c.GetQuotaRoot("INBOX").Wait()
	if err != nil {
		return
	}
	for _, q := range qs {
		if r, ok := q.Resources[imap.QuotaResourceStorage]; ok {
			if !plausibleQuota(r.Usage, r.Limit) {
				// Google Workspace reports its pooled storage as no usage
				// and a limit of exabytes: say nothing rather than that.
				return
			}
			a.meta.Lock()
			defer a.meta.Unlock()
			a.quota = protonmail.StorageInfo{
				Used: uint64(r.Usage) * 1024, Max: uint64(r.Limit) * 1024,
				Mail: uint64(r.Usage) * 1024, Updated: time.Now(),
			}
		}
	}
}

// plausibleQuota tells real numbers (in KiB) from placeholders.
func plausibleQuota(usage, limit int64) bool {
	const pib = 1 << 40 // KiB
	return limit > 0 && limit < pib && usage > 0
}

func (a *Account) Storage() protonmail.StorageInfo {
	a.meta.RLock()
	defer a.meta.RUnlock()
	return a.quota
}

func (a *Account) RefreshUser(ctx context.Context) error {
	err := a.withBg(func(c *imapclient.Client) error {
		a.refreshQuota(c)
		return nil
	})
	if err != nil {
		return err
	}
	// Servers without QUOTA (e.g. Seznam) or with a made-up one
	// (Google Workspace): add up the message sizes. Gmail's all-mail
	// folder is large, so that is done once an hour there.
	a.meta.RLock()
	known := a.quota.Max > 0
	recent := time.Since(a.quota.Updated) < time.Hour
	a.meta.RUnlock()
	if !known && !(a.gmail() && recent) {
		a.measureSize(ctx)
	}
	return nil
}

// sizeChunk is how many messages one FETCH RFC822.SIZE asks for. The
// connection is released between chunks, so a large folder does not keep
// unread counts and syncing waiting.
const sizeChunk = 2000

// measureSize adds up the size of all folders when the server does not
// report a quota: the UI then shows the used space without a limit.
func (a *Account) measureSize(ctx context.Context) {
	if !a.measuring.CompareAndSwap(false, true) {
		return
	}
	defer a.measuring.Store(false)
	a.meta.RLock()
	var boxes []string
	if a.gmail() {
		// Every message is in all mail once, whatever its labels; only
		// spam and the trash are outside it.
		for _, id := range []string{protonmail.AllMailID, protonmail.SpamID, protonmail.TrashID} {
			if mb, ok := a.roles[id]; ok {
				boxes = append(boxes, mb)
			}
		}
	} else {
		for _, mb := range a.roles {
			boxes = append(boxes, mb)
		}
		for _, u := range a.userBoxes {
			if mb, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(u.ID, "f.")); err == nil {
				boxes = append(boxes, string(mb))
			}
		}
	}
	a.meta.RUnlock()
	total, ok := a.addSizes(ctx, boxes)
	if !ok {
		return // cut short: keep the previous figure
	}
	a.meta.Lock()
	a.quota = protonmail.StorageInfo{Used: uint64(total), Mail: uint64(total), Updated: time.Now()}
	a.meta.Unlock()
}

// addSizes sums the sizes of the messages in boxes, holding the background
// connection for one folder status or one chunk of messages at a time.
func (a *Account) addSizes(ctx context.Context, boxes []string) (int64, bool) {
	var total int64
	for _, mb := range boxes {
		var n uint32
		done := false
		err := a.withBg(func(c *imapclient.Client) error {
			if c.Caps().Has(imap.CapStatusSize) {
				if st, err := c.Status(mb, &imap.StatusOptions{Size: true}).Wait(); err == nil && st.Size != nil {
					total += *st.Size
					done = true
					return nil
				}
			}
			st, err := c.Status(mb, &imap.StatusOptions{NumMessages: true}).Wait()
			if err == nil && st.NumMessages != nil {
				n = *st.NumMessages
			}
			return nil
		})
		if err != nil || ctx.Err() != nil {
			return 0, false
		}
		if done {
			continue
		}
		for from := uint32(1); from <= n; from += sizeChunk {
			to := min(from+sizeChunk-1, n)
			err := a.withBg(func(c *imapclient.Client) error {
				var set imap.SeqSet
				set.AddRange(from, to)
				selCmd := c.Select(mb, &imap.SelectOptions{ReadOnly: true})
				fetchCmd := c.Fetch(set, &imap.FetchOptions{RFC822Size: true})
				if _, err := selCmd.Wait(); err != nil {
					_, _ = fetchCmd.Collect()
					return nil
				}
				msgs, err := fetchCmd.Collect()
				if err != nil {
					return nil
				}
				for _, m := range msgs {
					total += m.RFC822Size
				}
				return nil
			})
			if err != nil || ctx.Err() != nil {
				return 0, false
			}
		}
	}
	return total, true
}
