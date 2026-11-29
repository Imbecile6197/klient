package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/diamondburned/gotk4-adwaita/pkg/adw"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"

	"github.com/Imbecile6197/klient/internal/cache"
	"github.com/Imbecile6197/klient/internal/config"
	"github.com/Imbecile6197/klient/internal/i18n"
	"github.com/Imbecile6197/klient/internal/imapmail"
	"github.com/Imbecile6197/klient/internal/mailbox"
	"github.com/Imbecile6197/klient/internal/protonmail"
	"github.com/Imbecile6197/klient/internal/secrets"
)

// A signed-out ("dormant") account is one of cfg.Accounts that has no open
// session: its saved login is missing or was rejected, or the server could not
// be reached. It is not in a.sessions on purpose: everything that runs for
// open accounts (events, spam filter, sync, tray, notifications) iterates the
// sessions and uses the account, and none of that can run without one.
//
// The invariant: every entry of cfg.Accounts is in a.sessions or in a.dormant
// (or, during startup, still being resumed). Every way an account fails to
// open ends in markDormant, so none disappears silently. The account switcher
// and the banner list the dormant ones, and choosing one starts the sign-in
// that fits the reason.

// reason says why an account is signed out.
type reason int

const (
	// reasonNotInKeyring: the keyring answered, and has no saved login. This
	// is what a changed or reset secret manager looks like.
	reasonNotInKeyring reason = iota
	// reasonSessionEnded: Proton rejected the refresh token.
	reasonSessionEnded
	// reasonKeysLocked: the mailbox keys cannot be unlocked.
	reasonKeysLocked
	// reasonKeyringUnavailable: the keyring is locked or not running.
	reasonKeyringUnavailable
	// reasonUnreachable: no network, or the server is busy or failing.
	reasonUnreachable
	// IMAP accounts:
	reasonPasswordMissing  // no password in the keyring
	reasonPasswordRejected // the server refused the password
	reasonCertUntrusted    // the server certificate is not trusted
	// reasonOther: anything else; the error is in detail.
	reasonOther
)

func (r reason) String() string {
	return [...]string{"not-in-keyring", "session-ended", "keys-locked", "keyring-unavailable",
		"unreachable", "password-missing", "password-rejected", "cert-untrusted", "other"}[r]
}

// needsLogin: only the user can fix it, by signing in again.
func (r reason) needsLogin() bool {
	switch r {
	case reasonNotInKeyring, reasonSessionEnded, reasonKeysLocked,
		reasonPasswordMissing, reasonPasswordRejected, reasonCertUntrusted:
		return true
	}
	return false
}

// retryable: it may work later without any action of the user.
func (r reason) retryable() bool {
	return r == reasonUnreachable || r == reasonKeyringUnavailable || r == reasonOther
}

// maxOtherRetries bounds the automatic retries of an error nobody understands.
const maxOtherRetries = 3

type dormant struct {
	id     string // the entry of cfg.Accounts: Proton login name, or "imap:<address>"
	info   config.AccountInfo
	reason reason
	detail string // error text, for the log and the page
	err    error  // the error itself (the certificate of reasonCertUntrusted)

	attempts int // automatic retries so far
	busy     bool
	timer    *time.Timer
}

func (d *dormant) isIMAP() bool { return strings.HasPrefix(d.id, "imap:") }

func (d *dormant) kind() mailbox.Kind {
	if k := mailbox.Kind(d.info.Kind); k != "" {
		return k
	}
	if d.isIMAP() {
		return mailbox.KindIMAP
	}
	return mailbox.KindProton
}

// address is how the account is named in messages: its address if known.
func (d *dormant) address() string {
	if d.info.Email != "" {
		return d.info.Email
	}
	return strings.TrimPrefix(d.id, "imap:")
}

// title is the name in the account list.
func (d *dormant) title() string {
	if d.info.Name != "" {
		return d.info.Name
	}
	return d.address()
}

func (d *dormant) canRetry() bool {
	return d.reason.retryable() && (d.reason != reasonOther || d.attempts < maxOtherRetries)
}

func (a *App) dormantOf(id string) *dormant {
	if id == "" {
		return nil
	}
	for _, d := range a.dormant {
		if strings.EqualFold(d.id, id) {
			return d
		}
	}
	return nil
}

// accountIndex is the position of an account in cfg.Accounts (the order of the
// sidebar); unknown ones sort last.
func (a *App) accountIndex(id string) int {
	for i, n := range a.cfg.Accounts {
		if strings.EqualFold(n, id) {
			return i
		}
	}
	return len(a.cfg.Accounts)
}

// accountInfo is what is known about an account that is not open.
func (a *App) accountInfo(id string) config.AccountInfo {
	if info, ok := a.cfg.AccountInfo[id]; ok {
		return info
	}
	if strings.HasPrefix(id, "imap:") {
		info := config.AccountInfo{Kind: "imap", Email: strings.TrimPrefix(id, "imap:")}
		if m, ok := a.mailServer(id); ok {
			info.Kind, info.Email, info.Name = m.Kind, m.Email, m.Name
		}
		return info
	}
	info := config.AccountInfo{Kind: "proton"}
	if strings.Contains(id, "@") {
		info.Email = id
	}
	return info
}

// rememberAccount stores what the account list needs to show the account
// while it is signed out. Called when an account is open.
func (a *App) rememberAccount(acc mailbox.Account) {
	id := acc.Username()
	info := config.AccountInfo{Kind: string(acc.Kind()), Email: acc.Email(), Name: acc.DisplayName(), UserID: acc.UserID()}
	if a.cfg.AccountInfo[id] == info {
		return
	}
	if a.cfg.AccountInfo == nil {
		a.cfg.AccountInfo = map[string]config.AccountInfo{}
	}
	a.cfg.AccountInfo[id] = info
	a.saveConfig()
}

// markDormant records that an account is signed out, shows it, and schedules
// a retry if waiting can help. It replaces an earlier entry of the account.
func (a *App) markDormant(d *dormant) {
	// What the caller does not know comes from the config.
	known := a.accountInfo(d.id)
	if d.info.Kind == "" {
		d.info.Kind = known.Kind
	}
	if d.info.Email == "" {
		d.info.Email = known.Email
	}
	if d.info.Name == "" {
		d.info.Name = known.Name
	}
	if d.info.UserID == "" {
		d.info.UserID = known.UserID
	}
	if old := a.dormantOf(d.id); old != nil {
		if old.timer != nil {
			old.timer.Stop()
		}
		a.dormant[slices.Index(a.dormant, old)] = d
	} else {
		a.dormant = append(a.dormant, d)
	}
	slices.SortStableFunc(a.dormant, func(x, y *dormant) int { return a.accountIndex(x.id) - a.accountIndex(y.id) })
	log.Printf("account %s: signed out (%s) %s", d.id, d.reason, d.detail)
	a.refreshDormantUI()
	a.scheduleRetry(d)
}

// clearDormant forgets a signed-out account (it is open now, or removed).
func (a *App) clearDormant(id string) {
	d := a.dormantOf(id)
	if d == nil {
		return
	}
	if d.timer != nil {
		d.timer.Stop()
	}
	a.dormant = slices.DeleteFunc(a.dormant, func(x *dormant) bool { return x == d })
	a.refreshDormantUI()
}

// adoptDormant is called when a login succeeded. If it was a signed-out
// account (the same login name, or the same Proton user under another
// spelling), that entry is taken over: the new login name replaces the old one
// in its place in the account list, so the account does not appear twice.
func (a *App) adoptDormant(acc mailbox.Account) {
	var d *dormant
	for _, x := range a.dormant {
		if strings.EqualFold(x.id, acc.Username()) || (acc.UserID() != "" && x.info.UserID == acc.UserID()) {
			d = x
			break
		}
	}
	if d == nil {
		return
	}
	if !strings.EqualFold(d.id, acc.Username()) {
		old, now := d.id, acc.Username()
		if i := a.accountIndex(old); i < len(a.cfg.Accounts) {
			if a.accountIndex(now) < len(a.cfg.Accounts) {
				a.cfg.Accounts = slices.Delete(a.cfg.Accounts, i, i+1)
			} else {
				a.cfg.Accounts[i] = now
			}
		}
		if strings.EqualFold(a.cfg.ActiveAccount, old) {
			a.cfg.ActiveAccount = now
		}
		if !d.isIMAP() {
			_ = secrets.DeleteProtonSession(old)
		}
		delete(a.cfg.AccountInfo, old)
	}
	a.clearDormant(d.id)
}

// refreshDormantUI redraws what shows signed-out accounts in the main window.
func (a *App) refreshDormantUI() {
	if a.mv == nil {
		return
	}
	a.mv.updateSignedOut()
	a.mv.updateAccountBadges()
}

// ---- Startup ---------------------------------------------------------------------

// resumeAccount opens one saved account at startup (off the UI thread) and
// reports the result, whatever it is, to resumeSettled. There is no way out of
// here that leaves the account neither open nor signed out.
func (a *App) resumeAccount(id string) {
	var acc mailbox.Account
	var d *dormant
	if strings.HasPrefix(id, "imap:") {
		acc, d = a.tryIMAP(id)
	} else {
		acc, d = a.tryProton(id)
	}
	ui(func() {
		a.resuming--
		if acc != nil {
			a.addSession(acc)
			if id == a.resumeActive || a.acc == nil {
				a.switchAccount(acc)
			}
		} else {
			a.markDormant(d)
		}
		a.resumeSettled()
	})
}

// resumeSettled runs after each account of the startup has been resolved.
// When all are, and none could be shown, it shows what the user can act on.
func (a *App) resumeSettled() {
	if a.resuming > 0 {
		return
	}
	log.Printf("accounts resumed: %d open, %d signed out", len(a.sessions), len(a.dormant))
	a.keyringReplaced = keyringLooksReplaced(len(a.cfg.Accounts), a.dormant)
	if a.keyringReplaced {
		log.Printf("none of the accounts has a saved login in the keyring: the secret manager was probably changed or reset")
	}
	a.refreshDormantUI()
	if a.acc != nil {
		return
	}
	// Nothing could be shown: the saved active account first.
	if d := a.dormantOf(a.resumeActive); d != nil {
		a.activateDormant(d)
	} else if len(a.dormant) > 0 {
		a.activateDormant(a.dormant[0])
	} else {
		a.showLogin("", "")
	}
}

// keyringLooksReplaced: with several accounts, none of which has a login in the
// keyring, the secret manager was changed or reset (one account missing alone
// is just that account).
func keyringLooksReplaced(accounts int, dormant []*dormant) bool {
	if accounts < 2 || len(dormant) != accounts {
		return false
	}
	for _, d := range dormant {
		if d.reason != reasonNotInKeyring {
			return false
		}
	}
	return true
}

// tryProton resumes a Proton account (off the UI thread). It returns the open
// account or the reason it is signed out.
func (a *App) tryProton(id string) (mailbox.Account, *dormant) {
	s, err := secrets.LoadProtonSession(id)
	switch {
	case err != nil:
		log.Printf("resume proton:%s: keyring error: %v", id, err)
		return nil, &dormant{id: id, reason: reasonKeyringUnavailable, detail: err.Error(), err: err}
	case s == nil:
		log.Printf("resume proton:%s: no saved login in the keyring", id)
		return nil, &dormant{id: id, reason: reasonNotInKeyring}
	}
	for attempt := 1; ; attempt++ {
		ctx, cancel := context.WithTimeout(a.ctx, 60*time.Second)
		pa, err := protonmail.Resume(ctx, a.mgr, s)
		cancel()
		if err == nil {
			log.Printf("resume proton:%s: ok (offline: %v)", id, pa.StartedOffline())
			return mailbox.Proton(pa), nil
		}
		kind := protonmail.ClassifyResume(err)
		log.Printf("resume proton:%s: attempt %d failed (kind %d): %v", id, attempt, kind, err)
		switch kind {
		case protonmail.ResumeUnreachable:
			return nil, &dormant{id: id, reason: reasonUnreachable, detail: err.Error(), err: err}
		case protonmail.ResumeKeysLocked:
			return nil, &dormant{id: id, reason: reasonKeysLocked, detail: err.Error(), err: err}
		}
		// The refresh token is used once. Another process (the Flatpak and a
		// native install share the keyring) may have refreshed it since we read
		// it: then the keyring has a newer one to try.
		if s2, e := secrets.LoadProtonSession(id); e == nil && s2 != nil && s2.RefreshToken != s.RefreshToken && attempt < 3 {
			log.Printf("resume proton:%s: the keyring has a newer session, trying it", id)
			s = s2
			continue
		}
		// An error nobody knows: once more before giving up.
		if kind == protonmail.ResumeOther && attempt == 1 {
			select {
			case <-time.After(3 * time.Second):
				continue
			case <-a.ctx.Done():
			}
		}
		return nil, &dormant{id: id, reason: reasonSessionEnded, detail: err.Error(), err: err}
	}
}

// tryIMAP opens an IMAP account (off the UI thread).
func (a *App) tryIMAP(id string) (mailbox.Account, *dormant) {
	label := strings.TrimPrefix(id, "imap:")
	set, ok := a.mailServerSync(id)
	if !ok {
		return nil, &dormant{id: id, reason: reasonOther, detail: fmt.Sprintf(i18n.T("the settings of account %s are missing"), label)}
	}
	pw, err := secrets.LoadMailPassword(id)
	switch {
	case err != nil:
		log.Printf("resume %s: keyring error: %v", id, err)
		return nil, &dormant{id: id, reason: reasonKeyringUnavailable, detail: err.Error(), err: err}
	case pw == "":
		log.Printf("resume %s: no saved password in the keyring", id)
		return nil, &dormant{id: id, reason: reasonPasswordMissing}
	}
	ctx, cancel := context.WithTimeout(a.ctx, 60*time.Second)
	defer cancel()
	acc, err := imapmail.Open(ctx, set, pw)
	if err == nil {
		log.Printf("resume %s: ok", id)
		return acc, nil
	}
	log.Printf("resume %s: %v", id, err)
	return nil, &dormant{id: id, reason: imapReason(err), detail: err.Error(), err: err}
}

// imapReason sorts the error of opening an IMAP account.
func imapReason(err error) reason {
	switch {
	case errors.Is(err, imapmail.ErrAuth):
		return reasonPasswordRejected
	case certError(err) != nil:
		return reasonCertUntrusted
	case imapmail.IsOffline(err):
		return reasonUnreachable
	}
	return reasonOther
}

// ---- Signing in again -------------------------------------------------------------

// activateDormant starts what fits the reason an account is signed out: the
// login form, the password or certificate dialog, or another try to connect.
func (a *App) activateDormant(d *dormant) {
	if demoMode() {
		a.toast(i18n.T("This is a demo: there is nothing to log in to."))
		return
	}
	switch {
	case d.isIMAP():
		switch d.reason {
		case reasonCertUntrusted:
			ce := certError(d.err)
			if ce == nil {
				a.retryDormant(d.id, true)
				return
			}
			a.askTrustCert(a.win, ce, func() {
				a.trustCert(d.id, ce)
				a.retryDormant(d.id, true)
			})
		case reasonPasswordMissing, reasonPasswordRejected:
			set, _ := a.mailServer(d.id)
			a.imapLogin(set)
		default:
			a.retryDormant(d.id, true)
		}
	case d.reason.needsLogin():
		a.showLogin(a.dormantMessage(d), d.id)
	default:
		a.retryDormant(d.id, true)
	}
}

// retryDormant tries to open a signed-out account again. interactive: the user
// asked, so show progress and, if it fails, what is wrong.
func (a *App) retryDormant(id string, interactive bool) {
	d := a.dormantOf(id)
	if d == nil || d.busy {
		return
	}
	d.busy = true
	if d.timer != nil {
		d.timer.Stop()
	}
	if interactive {
		a.loginFor = d.id
		if d.reason == reasonKeyringUnavailable {
			a.showStatus(i18n.T("Waiting for the keyring…"))
		} else {
			a.showStatus(i18n.T("Connecting…"))
		}
	}
	go func() {
		var acc mailbox.Account
		var nd *dormant
		if d.isIMAP() {
			acc, nd = a.tryIMAP(id)
		} else {
			acc, nd = a.tryProton(id)
		}
		ui(func() {
			d.busy = false
			if a.dormantOf(id) != d {
				// Signed in or removed in the meantime.
				if acc != nil {
					acc.Close()
				}
				return
			}
			if acc != nil {
				a.addSession(acc)
				if interactive || a.acc == nil {
					a.switchAccount(acc)
				}
				return
			}
			nd.attempts = d.attempts + 1
			a.markDormant(nd)
			if !interactive {
				return
			}
			// The user asked and is looking at "Connecting…": say what is wrong.
			// A Proton login replaces that page by its form; an IMAP dialog opens
			// over the page.
			if !nd.isIMAP() && nd.reason.needsLogin() {
				a.activateDormant(nd)
				return
			}
			a.showDormantPage(nd)
			if nd.isIMAP() && nd.reason.needsLogin() {
				a.activateDormant(nd)
			}
		})
	}()
}

// retryDelays are the waits before the automatic retries; the last one repeats.
var retryDelays = []time.Duration{10 * time.Second, 30 * time.Second, 2 * time.Minute, 5 * time.Minute}

// scheduleRetry retries an account that may come back by itself. Accounts are
// staggered, so they do not all refresh in the same second.
func (a *App) scheduleRetry(d *dormant) {
	if a.ctx == nil || !d.canRetry() {
		return
	}
	delay := retryDelays[min(d.attempts, len(retryDelays)-1)]
	delay += time.Duration(a.accountIndex(d.id)) * 3 * time.Second
	id := d.id
	d.timer = time.AfterFunc(delay, func() { ui(func() { a.retryDormant(id, false) }) })
}

// retryAllDormant runs when the network is back.
func (a *App) retryAllDormant() {
	for _, d := range slices.Clone(a.dormant) {
		if d.canRetry() {
			a.retryDormant(d.id, false)
		}
	}
}

// canShow reports whether acc can be shown now: it is open, or it is the
// combined view of several open accounts.
func (a *App) canShow(acc mailbox.Account) bool {
	if acc == nil {
		return false
	}
	if a.sessionOf(acc) != nil {
		return true
	}
	return a.unified != nil && acc == mailbox.Account(a.unified) && len(a.sessions) > 1
}

// showFallback shows something when the account on screen is gone or the user
// backs out of a login: what was shown before, any open account, a signed-out
// account, the login form.
func (a *App) showFallback() {
	switch {
	case a.canShow(a.returnTo):
		a.switchAccount(a.returnTo)
	case len(a.sessions) > 0:
		a.switchAccount(a.sessions[0].acc)
	case len(a.dormant) > 0:
		a.activateDormant(a.dormant[0])
	default:
		a.showLogin("", "")
	}
}

// ---- Texts -------------------------------------------------------------------------

// dormantMessage says why the account is signed out and what to do.
func (a *App) dormantMessage(d *dormant) string {
	switch d.reason {
	case reasonNotInKeyring:
		if a.keyringReplaced {
			return i18n.T("The secret manager seems to have changed or been reset: none of your accounts has a saved login in the keyring. Log in to each account again.")
		}
		return i18n.T("The system keyring has no saved login for this account, for example after a change of the secret manager or a reset of the keyring. Please log in again.")
	case reasonSessionEnded:
		return i18n.T("The Proton session has ended (for example after logging out on the web or in another app). Please log in again.")
	case reasonKeysLocked:
		return i18n.T("The mailbox keys could not be unlocked. Please log in again, and enter the mailbox password if your account has one.")
	case reasonKeyringUnavailable:
		return i18n.T("The system keyring is not available: ") + d.detail
	case reasonUnreachable:
		return i18n.T("Klient cannot reach the server right now and will try again by itself.")
	case reasonPasswordMissing:
		return i18n.T("No password is saved for this account. Please enter it again.")
	case reasonPasswordRejected:
		return fmt.Sprintf(i18n.T("Account %s: the server rejected the password"), d.address())
	case reasonCertUntrusted:
		return fmt.Sprintf(i18n.T("Account %s: the server certificate is not trusted"), d.address())
	}
	return fmt.Sprintf(i18n.T("Account %s could not be opened: %s"), d.address(), d.detail)
}

// rowStatus is the line under the name in the account list.
func rowStatus(d *dormant) string {
	switch {
	case d.reason == reasonKeyringUnavailable:
		return i18n.T("Keyring not available – click to retry")
	case d.reason.needsLogin():
		return i18n.T("Signed out – click to log in")
	}
	return i18n.T("Cannot connect – click to retry")
}

// signedOutBanner is the text and button of the banner over the message list;
// empty text means no banner.
func (a *App) signedOutBanner() (text, button string) {
	n := len(a.dormant)
	if n == 0 {
		return "", ""
	}
	d := a.dormant[0]
	login := i18n.T("Log In")
	switch {
	case a.keyringReplaced:
		return i18n.T("The secret manager changed or was reset. Log in to your accounts again."), login
	case n > 1:
		return fmt.Sprintf(i18n.N("%d account is signed out", "%d accounts are signed out", n), n), login
	case d.reason.needsLogin():
		return fmt.Sprintf(i18n.T("%s is signed out"), d.address()), login
	}
	return fmt.Sprintf(i18n.T("%s cannot connect"), d.address()), i18n.T("Try Again")
}

// ---- Pages -------------------------------------------------------------------------

// showDormantPage shows what is wrong with a signed-out account that has no
// login form: the reason, and the ways out.
func (a *App) showDormantPage(d *dormant) {
	if a.mv != nil {
		a.returnTo = a.acc
	}
	a.mv = nil
	a.loginFor = d.id

	sp := adw.NewStatusPage()
	switch {
	case d.reason == reasonUnreachable:
		sp.SetIconName("network-offline-symbolic")
	case d.reason == reasonKeyringUnavailable:
		sp.SetIconName("dialog-password-symbolic")
	default:
		sp.SetIconName("dialog-warning-symbolic")
	}
	sp.SetTitle(d.address())

	// The message goes into a label: it may hold server text, and a status
	// page description would read it as markup.
	msg := gtk.NewLabel(a.dormantMessage(d))
	msg.SetWrap(true)
	msg.SetJustify(gtk.JustifyCenter)
	msg.SetSelectable(true)

	box := gtk.NewBox(gtk.OrientationVertical, 18)
	box.Append(msg)
	buttons := gtk.NewBox(gtk.OrientationHorizontal, 12)
	buttons.SetHAlign(gtk.AlignCenter)
	if d.canRetry() {
		retry := gtk.NewButtonWithLabel(i18n.T("Try Again"))
		retry.AddCSSClass("suggested-action")
		retry.AddCSSClass("pill")
		retry.ConnectClicked(func() { a.retryDormant(d.id, true) })
		buttons.Append(retry)
	}
	login := gtk.NewButtonWithLabel(i18n.T("Log In with Password"))
	login.AddCSSClass("pill")
	login.ConnectClicked(func() {
		if d.isIMAP() {
			set, _ := a.mailServer(d.id)
			a.imapLogin(set)
		} else {
			a.showLogin(a.dormantMessage(d), d.id)
		}
	})
	buttons.Append(login)
	box.Append(buttons)
	a.appendDormantExtras(box, d)

	clamp := adw.NewClamp()
	clamp.SetMaximumSize(460)
	clamp.SetChild(box)
	sp.SetChild(clamp)

	tv := adw.NewToolbarView()
	hb := adw.NewHeaderBar()
	hb.SetShowTitle(false)
	if len(a.sessions) > 0 {
		back := gtk.NewButtonWithLabel(i18n.T("Back"))
		back.ConnectClicked(a.showFallback)
		hb.PackStart(back)
	}
	tv.AddTopBar(hb)
	tv.SetContent(sp)
	a.toasts.SetChild(tv)
	a.win.SetTitle("Klient")
}

// appendDormantExtras adds what both pages of a signed-out account offer under
// their main buttons: the other signed-out accounts, and removing this one.
func (a *App) appendDormantExtras(box *gtk.Box, d *dormant) {
	var others []*dormant
	for _, o := range a.dormant {
		if o != d {
			others = append(others, o)
		}
	}
	if len(others) > 0 {
		head := gtk.NewLabel(i18n.T("Other signed-out accounts"))
		head.AddCSSClass("dim-label")
		head.SetMarginTop(12)
		box.Append(head)
		for _, o := range others {
			o := o
			b := gtk.NewButtonWithLabel(o.address())
			b.AddCSSClass("flat")
			b.SetHAlign(gtk.AlignCenter)
			b.ConnectClicked(func() { a.activateDormant(o) })
			box.Append(b)
		}
	}
	remove := gtk.NewButtonWithLabel(i18n.T("Remove This Account"))
	remove.AddCSSClass("flat")
	remove.AddCSSClass("destructive-action")
	remove.SetHAlign(gtk.AlignCenter)
	remove.SetMarginTop(12)
	remove.ConnectClicked(func() { a.confirmRemoveDormant(d) })
	box.Append(remove)
}

// ---- Removing a signed-out account -------------------------------------------------

// unsentCount counts the messages waiting in the outbox of a signed-out account
// (they live in its encrypted cache): -1 when that cannot be read.
func (a *App) unsentCount(d *dormant) int {
	var path, keyName string
	if d.isIMAP() {
		path, keyName = imapmail.CacheFile(d.id), d.id
	} else {
		if d.info.UserID == "" {
			return -1
		}
		path, keyName = protonmail.CacheFile(d.info.UserID), d.info.UserID
	}
	if _, err := os.Stat(path); err != nil {
		return 0 // no cache, nothing waiting
	}
	key, ok := secrets.ExistingCacheKey(keyName)
	if !ok {
		return -1
	}
	c, err := cache.Open(path, key)
	if err != nil {
		return -1
	}
	defer c.Close()
	var items []json.RawMessage
	if !c.Get(outboxKey, &items) {
		return 0
	}
	return len(items)
}

func (a *App) confirmRemoveDormant(d *dormant) {
	var body string
	if d.isIMAP() {
		body = i18n.T("The account is removed from Klient, together with its saved password and its offline cache on this computer. Mail on the server is not touched. If you created an app password for Klient, you can delete it at your mail provider.")
	} else {
		body = i18n.T("The account is removed from Klient, together with its saved login and its offline cache on this computer. Klient also tries to end the session on Proton's server; if that is not possible now, you can end it in your Proton account settings. Mail on the server is not touched.")
	}
	switch n := a.unsentCount(d); {
	case n > 0:
		body += "\n\n" + fmt.Sprintf(i18n.N("%d message waiting to be sent will be deleted with it.", "%d messages waiting to be sent will be deleted with it.", n), n)
	case n < 0:
		body += "\n\n" + i18n.T("Messages waiting to be sent from this account, if there are any, will be deleted with it.")
	}
	dlg := adw.NewAlertDialog(fmt.Sprintf(i18n.T("Remove %s?"), d.address()), body)
	dlg.AddResponse("cancel", i18n.T("Cancel"))
	dlg.AddResponse("remove", i18n.T("Remove"))
	dlg.SetResponseAppearance("remove", adw.ResponseDestructive)
	dlg.SetCloseResponse("cancel")
	dlg.ConnectResponse(func(r string) {
		if r == "remove" {
			a.removeDormant(d)
		}
	})
	dlg.Present(a.win)
}

// forgetDormant removes everything Klient keeps for a signed-out account on
// this computer: the entries of the config, the saved login, the offline cache
// and its key. It returns the saved Proton session (for ending it on the
// server) and the keyring's error, if any. No UI.
func (a *App) forgetDormant(d *dormant) (*secrets.ProtonSession, error) {
	id := d.id
	var sess *secrets.ProtonSession
	var err error
	if d.isIMAP() {
		set, ok := a.mailServer(id)
		if !ok {
			set = config.MailServer{Email: strings.TrimPrefix(id, "imap:")}
		}
		err = imapmail.ForgetLocal(set)
		a.cfg.MailServers = slices.DeleteFunc(a.cfg.MailServers, func(m config.MailServer) bool { return m.ID() == id })
	} else {
		sess, _ = secrets.LoadProtonSession(id)
		userID := d.info.UserID
		if userID == "" && sess != nil {
			userID = sess.UserID
		}
		err = protonmail.ForgetLocal(id, userID)
	}
	a.cfg.Accounts = slices.DeleteFunc(a.cfg.Accounts, func(n string) bool { return strings.EqualFold(n, id) })
	delete(a.cfg.AccountInfo, id)
	delete(a.cfg.HiddenFolders, id)
	if strings.EqualFold(a.cfg.ActiveAccount, id) {
		a.cfg.ActiveAccount = ""
	}
	a.clearDormant(id)
	return sess, err
}

// removeDormant removes a signed-out account. Local data goes first and cannot
// fail halfway; ending the session on Proton's server is best effort, in the
// background, with a time limit.
func (a *App) removeDormant(d *dormant) {
	id := d.id
	sess, err := a.forgetDormant(d)
	a.saveConfig()
	log.Printf("account %s: removed", id)
	if strings.EqualFold(a.loginFor, id) {
		a.loginFor = ""
		a.showFallback()
	}
	if err != nil {
		a.toast(i18n.T("The account was removed, but the keyring reported: ") + err.Error())
	}
	if sess == nil {
		return
	}
	s := *sess
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
		defer cancel()
		if err := protonmail.RevokeSession(ctx, a.mgr, s); err != nil {
			log.Printf("account %s: the session could not be ended on the server: %v", id, err)
			ui(func() {
				a.toast(i18n.T("The account was removed, but its session could not be ended on Proton's server. You can end it in your Proton account settings."))
			})
		}
	}()
}

// ---- Sessions that could not be saved ----------------------------------------------

// saveWatchLoop retries saving the sessions the keyring refused. A refresh
// token is used once, so a session that is not saved is lost at the next
// start; the keyring may be back (unlocked, started) within minutes.
func (a *App) saveWatchLoop() {
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-time.After(2 * time.Minute):
		}
		ui(a.retryUnsaved)
	}
}

func (a *App) retryUnsaved() {
	for _, s := range a.sessions {
		p := mailbox.AsProton(s.acc)
		if p == nil || p.SaveError() == nil {
			continue
		}
		go func() {
			err := p.RetrySave()
			ui(func() { a.afterSaveRetry(p, err) })
		}()
	}
}

// afterSaveRetry shows the result of a retry (the toast for a failure only once).
func (a *App) afterSaveRetry(p *protonmail.Account, err error) {
	if a.mv != nil {
		a.mv.updateUnsaved()
	}
	if err == nil {
		a.toast(i18n.T("The session was saved to the keyring."))
		return
	}
	for _, s := range a.sessions {
		if mailbox.AsProton(s.acc) == p && !s.saveWarned {
			s.saveWarned = true
			a.toast(i18n.T("The session cannot be saved to the keyring; you will have to log in again after restarting."))
		}
	}
}

// warnUnsaved tells the user at once when a login worked but could not be saved.
func (a *App) warnUnsaved(acc mailbox.Account) {
	p := mailbox.AsProton(acc)
	if p == nil || p.SaveError() == nil {
		return
	}
	if s := a.sessionOf(acc); s != nil {
		if s.saveWarned {
			return
		}
		s.saveWarned = true
	}
	a.toast(i18n.T("The session cannot be saved to the keyring; you will have to log in again after restarting."))
	if a.mv != nil {
		a.mv.updateUnsaved()
	}
}

// unsavedShown is the shown account when it is a Proton account whose session
// is not saved.
func (a *App) unsavedShown() *protonmail.Account {
	if a.acc == nil {
		return nil
	}
	if p := mailbox.AsProton(a.acc); p != nil && p.SaveError() != nil {
		return p
	}
	return nil
}

// retrySaveShown is the button of the banner about an unsaved session.
func (a *App) retrySaveShown() {
	p := a.unsavedShown()
	if p == nil {
		return
	}
	go func() {
		err := p.RetrySave()
		ui(func() { a.afterSaveRetry(p, err) })
	}()
}
