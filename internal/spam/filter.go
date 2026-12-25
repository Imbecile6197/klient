package spam

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ProtonMail/go-proton-api"

	"github.com/Imbecile6197/klient/internal/ai"
	"github.com/Imbecile6197/klient/internal/config"
	"github.com/Imbecile6197/klient/internal/i18n"
	"github.com/Imbecile6197/klient/internal/mailparse"
	"github.com/Imbecile6197/klient/internal/protonmail"
)

// Decision is the stored outcome for one message.
type Decision struct {
	MessageID string     `json:"message_id"`
	From      string     `json:"from"`
	Subject   string     `json:"subject"`
	Spam      bool       `json:"spam"`
	Verdict   ai.Verdict `json:"verdict"`
	Hits      []string   `json:"hits"`
	Source    string     `json:"source"` // "ai", "blocklist", "dangerous-link", "allowlist", "denylist", "user"
	Time      time.Time  `json:"time"`
	// Retry: the AI could not be asked (no connection, the service down),
	// so this is only a fallback; the message is judged again later.
	Retry bool `json:"retry,omitempty"`
}

// RetryAfter is how long a fallback verdict stands before the AI is asked
// again.
const RetryAfter = 30 * time.Minute

// Judged reports whether the message has a verdict that stands: a fallback
// made while the AI was not available counts only until RetryAfter.
func (f *Filter) Judged(id string) bool {
	d, ok := f.Decision(id)
	return ok && !retryDue(d, time.Now())
}

func retryDue(d Decision, now time.Time) bool {
	return d.Retry && now.Sub(d.Time) >= RetryAfter
}

type state struct {
	Allow     map[string]bool     `json:"allow"` // addresses or "@domain"
	Deny      map[string]bool     `json:"deny"`
	Decisions map[string]Decision `json:"decisions"`
	Contacts  map[string]bool     `json:"contacts"` // addresses the user has written to
}

// Filter classifies incoming mail. The AI makes the decision; blocklist hits
// and user lists are passed to it as evidence. Without an AI client it falls
// back to lists and blocklists only.
type Filter struct {
	Lists *Blocklists
	cfg   config.Config

	mu       sync.Mutex
	st       state
	aiCli    *ai.Client
	onChange func()
}

func NewFilter(cfg config.Config, lists *Blocklists) *Filter {
	f := &Filter{Lists: lists, cfg: cfg}
	f.st = state{Allow: map[string]bool{}, Deny: map[string]bool{}, Decisions: map[string]Decision{}, Contacts: map[string]bool{}}
	if b, err := os.ReadFile(statePath()); err == nil {
		_ = json.Unmarshal(b, &f.st)
	}
	for _, m := range []*map[string]bool{&f.st.Allow, &f.st.Deny, &f.st.Contacts} {
		if *m == nil {
			*m = map[string]bool{}
		}
	}
	if f.st.Decisions == nil {
		f.st.Decisions = map[string]Decision{}
	}
	return f
}

func (f *Filter) SetConfig(cfg config.Config) {
	f.mu.Lock()
	f.cfg = cfg
	f.mu.Unlock()
}

func (f *Filter) SetAI(c *ai.Client) {
	f.mu.Lock()
	f.aiCli = c
	f.mu.Unlock()
}

func statePath() string { return filepath.Join(config.DataDir(), "spamfilter.json") }

func (f *Filter) saveLocked() {
	// Keep the decision log bounded.
	if len(f.st.Decisions) > 5000 {
		cutoff := time.Now().AddDate(0, -3, 0)
		for id, d := range f.st.Decisions {
			if d.Time.Before(cutoff) {
				delete(f.st.Decisions, id)
			}
		}
	}
	_ = os.MkdirAll(config.DataDir(), 0o700)
	b, _ := json.Marshal(f.st)
	tmp := statePath() + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, statePath())
	}
}

func listed(m map[string]bool, addr string) bool {
	addr = strings.ToLower(addr)
	if m[addr] {
		return true
	}
	if i := strings.LastIndexByte(addr, '@'); i >= 0 {
		return m[addr[i:]]
	}
	return false
}

// Decision returns a stored decision for a message, if any.
func (f *Filter) Decision(id string) (Decision, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	d, ok := f.st.Decisions[id]
	return d, ok
}

// RecordContact remembers that the user sent mail to addr.
func (f *Filter) RecordContact(addr string) {
	f.mu.Lock()
	addr = strings.ToLower(addr)
	known := f.st.Contacts[addr]
	f.st.Contacts[addr] = true
	f.saveLocked()
	f.mu.Unlock()
	if !known {
		f.changed()
	}
}

// SenderLists are copies of the allowed and blocked senders and the
// contacts.
type SenderLists struct {
	Allow, Deny, Contacts map[string]bool
}

func (f *Filter) SenderLists() SenderLists {
	f.mu.Lock()
	defer f.mu.Unlock()
	return SenderLists{Allow: copySet(f.st.Allow), Deny: copySet(f.st.Deny), Contacts: copySet(f.st.Contacts)}
}

// SetSenderLists replaces the lists (with what the other computers share);
// it does not report a change.
func (f *Filter) SetSenderLists(l SenderLists) {
	f.mu.Lock()
	f.st.Allow, f.st.Deny, f.st.Contacts = copySet(l.Allow), copySet(l.Deny), copySet(l.Contacts)
	f.saveLocked()
	f.mu.Unlock()
}

func copySet(m map[string]bool) map[string]bool {
	out := make(map[string]bool, len(m))
	for k, v := range m {
		if v {
			out[k] = true
		}
	}
	return out
}

// OnListsChange is called (outside the lock) when the user changed a list.
func (f *Filter) OnListsChange(fn func()) {
	f.mu.Lock()
	f.onChange = fn
	f.mu.Unlock()
}

func (f *Filter) changed() {
	f.mu.Lock()
	fn := f.onChange
	f.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// Feedback records a user correction: the sender goes to the allow or deny
// list so future mail is handled accordingly.
func (f *Filter) Feedback(msgID, from string, isSpam bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	from = strings.ToLower(from)
	if isSpam {
		delete(f.st.Allow, from)
		f.st.Deny[from] = true
	} else {
		delete(f.st.Deny, from)
		f.st.Allow[from] = true
	}
	d := f.st.Decisions[msgID]
	d.MessageID, d.From, d.Spam, d.Source, d.Time = msgID, from, isSpam, "user", time.Now()
	f.st.Decisions[msgID] = d
	f.saveLocked()
	go f.changed() // f.mu is held here
}

var ipRe = regexp.MustCompile(`\[(\d{1,3}(?:\.\d{1,3}){3}|[0-9a-fA-F:]{3,})\]`)

// receivedIPs extracts public IPs from Received headers.
func receivedIPs(headers map[string][]string) []netip.Addr {
	var out []netip.Addr
	for k, vals := range headers {
		if !strings.EqualFold(k, "Received") {
			continue
		}
		for _, v := range vals {
			for _, m := range ipRe.FindAllStringSubmatch(v, -1) {
				if ip, err := netip.ParseAddr(m[1]); err == nil && ip.IsGlobalUnicast() && !ip.IsPrivate() {
					out = append(out, ip)
				}
			}
		}
	}
	return out
}

func header(headers map[string][]string, name string) string {
	for k, v := range headers {
		if strings.EqualFold(k, name) && len(v) > 0 {
			return strings.Join(v, " | ")
		}
	}
	return ""
}

// Evaluate classifies msg. It does not move anything; see Apply.
func (f *Filter) Evaluate(ctx context.Context, msg *protonmail.Message) Decision {
	from := ""
	if msg.Meta.Sender != nil {
		from = strings.ToLower(msg.Meta.Sender.Address)
	}
	d := Decision{MessageID: msg.Meta.ID, From: from, Subject: msg.Meta.Subject, Time: time.Now()}

	f.mu.Lock()
	allowed, denied := listed(f.st.Allow, from), listed(f.st.Deny, from)
	known := f.st.Contacts[from]
	aiCli := f.aiCli
	cfg := f.cfg
	f.mu.Unlock()

	// Evidence from blocklists.
	for _, ip := range receivedIPs(msg.Headers) {
		if feed := f.Lists.CheckIP(ip); feed != "" {
			d.Hits = append(d.Hits, fmt.Sprintf(i18n.T("IP %s in %s"), ip, feed))
		}
	}
	if i := strings.LastIndexByte(from, '@'); i >= 0 {
		if feed := f.Lists.CheckDomain(from[i+1:]); feed != "" {
			d.Hits = append(d.Hits, fmt.Sprintf(i18n.T("sender domain %s in %s"), from[i+1:], feed))
		}
	}
	// A link to a page listed as phishing or malware makes the message spam
	// whatever the AI says; other link hits are evidence only.
	var dangerous []string
	seen := map[string]bool{}
	for _, link := range msg.Links {
		u, err := url.Parse(link)
		if err != nil || u.Hostname() == "" {
			continue
		}
		if feed := f.Lists.CheckLink(link); feed != "" {
			if !seen[link] {
				seen[link] = true
				dangerous = append(dangerous, fmt.Sprintf(i18n.T("link to %s in %s"), shortLink(u), feed))
			}
			continue
		}
		if seen[u.Hostname()] {
			continue
		}
		seen[u.Hostname()] = true
		if feed := f.Lists.CheckDomain(u.Hostname()); feed != "" {
			d.Hits = append(d.Hits, fmt.Sprintf(i18n.T("link to %s in %s"), u.Hostname(), feed))
		}
	}
	d.Hits = append(d.Hits, dangerous...)
	forced := func() {
		if len(dangerous) > 0 {
			d.Spam, d.Source = true, "dangerous-link"
		}
	}

	var flags []string
	fl := msg.Meta.Flags
	for _, x := range []struct {
		f    proton.MessageFlag
		name string
	}{
		{proton.MessageFlagSpamAuto, i18n.T("Proton: spam")},
		{proton.MessageFlagPhishingAuto, i18n.T("Proton: phishing")},
		{proton.MessageFlagSPFFail, i18n.T("SPF failed")},
		{proton.MessageFlagDKIMFail, i18n.T("DKIM failed")},
		{proton.MessageFlagDMARCFail, i18n.T("DMARC failed")},
		{proton.MessageFlagDMARCPass, i18n.T("DMARC passed")},
	} {
		if fl.Has(x.f) {
			flags = append(flags, x.name)
		}
	}

	if aiCli.HasSpam() && cfg.SpamFilterEnabled {
		body := msg.Text
		if r := []rune(body); len(r) > cfg.SpamBodyChars {
			body = string(r[:cfg.SpamBodyChars]) + i18n.T("\n[… shortened …]")
		}
		to := ""
		for i, a := range msg.Meta.ToList {
			if i > 0 {
				to += ", "
			}
			to += mailparse.DisplayAddress(a)
		}
		sender := from
		if msg.Meta.Sender != nil {
			sender = mailparse.DisplayAddress(msg.Meta.Sender)
		}
		in := ai.SpamInput{
			From: sender, To: to, Subject: msg.Meta.Subject, Body: body,
			ReplyTo:        header(msg.Headers, "Reply-To"),
			Authentication: header(msg.Headers, "Authentication-Results"),
			BlocklistHits:  d.Hits, ProtonFlags: flags,
			UserAllowed: allowed, UserBlocked: denied, KnownContact: known,
		}
		// Local models on a CPU need minutes, not seconds.
		cctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		v, err := aiCli.ClassifySpam(cctx, in)
		cancel()
		if err == nil {
			d.Verdict, d.Source = v, "ai"
			d.Spam = v.SpamProbability >= cfg.SpamThreshold
			forced()
			f.store(d)
			return d
		}
		d.Verdict.Reason = i18n.T("AI unavailable: ") + err.Error()
		d.Retry = true
	}

	// Fallback without AI.
	switch {
	case allowed:
		d.Source, d.Spam = "allowlist", false
	case denied:
		d.Source, d.Spam = "denylist", true
	case len(d.Hits) > 0:
		d.Source, d.Spam = "blocklist", true
	default:
		d.Source = "none"
	}
	forced()
	f.store(d)
	return d
}

// shortLink shows a link without its scheme and query, shortened.
func shortLink(u *url.URL) string {
	s := u.Host + u.EscapedPath()
	if r := []rune(s); len(r) > 60 {
		s = string(r[:59]) + "…"
	}
	return s
}

// Remember stores a decision made elsewhere (the demo account).
func (f *Filter) Remember(d Decision) { f.store(d) }

func (f *Filter) store(d Decision) {
	f.mu.Lock()
	f.st.Decisions[d.MessageID] = d
	f.saveLocked()
	f.mu.Unlock()
}

// ProcessNew evaluates a newly arrived inbox message and moves it to Spam when
// the decision says so. It returns the decision and whether it was moved.
// Mailbox is what the filter needs from an account.
type Mailbox interface {
	Get(ctx context.Context, id string) (*protonmail.Message, error)
	Move(ctx context.Context, folderID string, ids ...string) error
}

func (f *Filter) ProcessNew(ctx context.Context, acc Mailbox, meta protonmail.Summary) (Decision, bool, error) {
	inInbox := false
	for _, l := range meta.LabelIDs {
		if l == protonmail.InboxID {
			inInbox = true
		}
	}
	if !inInbox {
		return Decision{}, false, nil
	}
	if d, ok := f.Decision(meta.ID); ok && !retryDue(d, time.Now()) {
		return d, false, nil
	}
	msg, err := acc.Get(ctx, meta.ID)
	if err != nil {
		return Decision{}, false, err
	}
	d := f.Evaluate(ctx, msg)
	if !d.Spam {
		return d, false, nil
	}
	if err := acc.Move(ctx, protonmail.SpamID, meta.ID); err != nil {
		// Still in the inbox: with a verdict that stands, the message would
		// count as done and stay there. Try again after RetryAfter.
		d.Retry = true
		f.store(d)
		return d, false, err
	}
	return d, true, nil
}
