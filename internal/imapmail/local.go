package imapmail

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"github.com/Imbecile6197/klient/internal/i18n"
	"github.com/Imbecile6197/klient/internal/protonmail"
)

// ---- Threads -----------------------------------------------------------------------

var msgIDRe = regexp.MustCompile(`<[^<>\s]+>`)

// headerValue extracts one (possibly folded) header from a header block.
func headerValue(block, name string) string {
	var out []string
	in := false
	for _, line := range strings.Split(strings.ReplaceAll(block, "\r\n", "\n"), "\n") {
		if in && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) {
			out = append(out, strings.TrimSpace(line))
			continue
		}
		in = false
		if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), name) {
			in = true
			out = append(out, strings.TrimSpace(v))
		}
	}
	return strings.Join(out, " ")
}

// conversationID groups a message with its replies: the thread's root is the
// first ID in References, else the message it answers, else itself.
func conversationID(references string, inReplyTo []string, messageID string) string {
	root := ""
	if ids := msgIDRe.FindAllString(references, -1); len(ids) > 0 {
		root = ids[0]
	} else if len(inReplyTo) > 0 {
		root = inReplyTo[0]
	} else {
		root = messageID
	}
	root = strings.Trim(strings.TrimSpace(root), "<>")
	if root == "" {
		return ""
	}
	return "t." + base64.RawURLEncoding.EncodeToString([]byte(root))
}

func rootOf(conversationID string) (string, bool) {
	if !strings.HasPrefix(conversationID, "t.") {
		return "", false
	}
	b, err := base64.RawURLEncoding.DecodeString(conversationID[2:])
	return string(b), err == nil && len(b) > 0
}

// ThreadMessages finds all messages of a conversation in the usual folders
// (and Trash/Spam when includeHidden), oldest first.
func (a *Account) ThreadMessages(ctx context.Context, conversationID string, includeHidden bool) ([]protonmail.Summary, error) {
	folders := []string{protonmail.InboxID, protonmail.SentID, protonmail.ArchiveID, protonmail.SnoozedID}
	if a.gmail() {
		// Gmail's archive is All Mail, which also holds the sent mail:
		// searching Sent as well only costs time. Inbox and snoozed copies
		// come first, so that those are the ones shown.
		folders = []string{protonmail.InboxID, protonmail.SnoozedID, protonmail.AllMailID}
	}
	if includeHidden {
		folders = append(folders, protonmail.TrashID, protonmail.SpamID)
	}
	out, err := a.searchThread(ctx, conversationID, folders, false)
	if err != nil && IsOffline(err) && a.cache != nil {
		cached, cerr := a.cache.Conversation(conversationID)
		return uniqueMessages(cached), cerr
	}
	return out, err
}

// searchThread asks the server for a conversation's messages in folders,
// oldest first. strict: a folder that cannot be opened is an error instead
// of being left out.
func (a *Account) searchThread(ctx context.Context, conversationID string, folders []string, strict bool) ([]protonmail.Summary, error) {
	var criteria *imap.SearchCriteria
	if thrid, ok := gmailThreadOf(conversationID); ok {
		criteria = &imap.SearchCriteria{GmailThreadID: thrid}
	} else if root, ok := rootOf(conversationID); ok {
		criteria = &imap.SearchCriteria{Or: [][2]imap.SearchCriteria{{
			{Header: []imap.SearchCriteriaHeaderField{{Key: "Message-ID", Value: root}}},
			{Or: [][2]imap.SearchCriteria{{
				{Header: []imap.SearchCriteriaHeaderField{{Key: "References", Value: root}}},
				{Header: []imap.SearchCriteriaHeaderField{{Key: "In-Reply-To", Value: root}}},
			}}},
		}}}
	} else {
		return nil, nil
	}
	var out []protonmail.Summary
	// One message can sit in several of these folders: Gmail keeps every
	// message also in All Mail (its archive), mail to yourself is in Inbox
	// and Sent. Show each once, the copy from the first folder.
	var seen map[string]bool
	err := a.withCtx(ctx, func(c *imapclient.Client) error {
		// A second try after a dropped connection starts anew.
		out, seen = nil, map[string]bool{}
		for _, f := range folders {
			mb, err := a.mailboxOf(f)
			if err != nil {
				continue
			}
			// Both sent at once: one round trip less per folder. The server
			// answers them in order, so the search runs in mb.
			selCmd := c.Select(mb, nil)
			searchCmd := c.UIDSearch(criteria, nil)
			sel, err := selCmd.Wait()
			res, serr := searchCmd.Wait()
			if err != nil {
				if strict {
					return err
				}
				continue // the search ran in the previous folder: ignore it
			}
			if serr != nil {
				return serr
			}
			found, err := a.fetchUIDs(c, mb, sel.UIDValidity, pageOf(res.AllUIDs(), 0, 150))
			if err != nil {
				return err
			}
			for _, s := range found {
				if s.ConversationID != conversationID {
					continue
				}
				if s.ExternalID != "" {
					if seen[s.ExternalID] {
						continue
					}
					seen[s.ExternalID] = true
				}
				out = append(out, s)
			}
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time < out[j].Time })
	return out, err
}

// uniqueMessages keeps the first copy of each Message-ID.
func uniqueMessages(in []protonmail.Summary) []protonmail.Summary {
	seen := map[string]bool{}
	out := in[:0:0]
	for _, s := range in {
		if s.ExternalID != "" {
			if seen[s.ExternalID] {
				continue
			}
			seen[s.ExternalID] = true
		}
		out = append(out, s)
	}
	return out
}

// ---- Local folders (snooze, scheduled) --------------------------------------------------

var localFolderNames = map[string]string{
	protonmail.SnoozedID:   i18n.T("Snoozed"),
	protonmail.ScheduledID: i18n.T("Scheduled"),
}

// ensureFolder creates the mailbox of a Klient folder on first use.
func (a *Account) ensureFolder(id string) (string, error) {
	var name string
	err := a.with(func(c *imapclient.Client) error {
		a.meta.RLock()
		mb, ok := a.roles[id]
		delim := a.delim
		a.meta.RUnlock()
		if ok {
			name = mb
			return nil
		}
		want := localFolderNames[id]
		err := c.Create(want, nil).Wait()
		if err != nil && delim != 0 {
			// Some servers keep all folders under INBOX.
			want = "INBOX" + string(delim) + want
			err = c.Create(want, nil).Wait()
		}
		if err != nil {
			return fmt.Errorf(i18n.T("cannot create folder %s on the server: %w"), localFolderNames[id], err)
		}
		if err := a.loadFolders(); err != nil {
			return err
		}
		a.meta.Lock()
		name = a.roles[id]
		if name == "" {
			a.roles[id], name = want, want
		}
		a.meta.Unlock()
		return nil
	})
	return name, err
}

type localState struct {
	Snoozed   map[string]int64 // conversation ID -> return time
	Scheduled map[string]int64 // message ID in the Scheduled folder -> send time
}

func (a *Account) loadLocal() localState {
	st := localState{Snoozed: map[string]int64{}, Scheduled: map[string]int64{}}
	if a.cache != nil {
		a.cache.Get("imap-local", &st)
	}
	if st.Snoozed == nil {
		st.Snoozed = map[string]int64{}
	}
	if st.Scheduled == nil {
		st.Scheduled = map[string]int64{}
	}
	return st
}

func (a *Account) saveLocal(st localState) error {
	if a.cache == nil {
		return errors.New(i18n.T("without the offline cache Klient cannot remember the time – turn it on in Preferences"))
	}
	if err := a.cache.Set("imap-local", st); err != nil {
		return err
	}
	a.planChanged()
	return nil
}

// updateLocal changes the plan. Reading, changing and writing happen under
// one lock: a plan read before a slow server answer would otherwise be
// written over what was planned meanwhile.
func (a *Account) updateLocal(f func(st *localState)) error {
	a.localMu.Lock()
	defer a.localMu.Unlock()
	st := a.loadLocal()
	f(&st)
	return a.saveLocal(st)
}

// inFolder returns the IDs of a conversation's messages in one folder, as
// the server has them now (never from the offline cache).
func (a *Account) inFolder(ctx context.Context, conversationID, folderID string) ([]string, error) {
	msgs, err := a.searchThread(ctx, conversationID, []string{folderID}, true)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, m := range msgs {
		ids = append(ids, m.ID)
	}
	return ids, nil
}

// Snooze moves conversations from the inbox to i18n.T("Snoozed"); Klient moves
// them back at t (if it runs then, otherwise as soon as it starts).
func (a *Account) Snooze(ctx context.Context, conversationIDs []string, t time.Time) error {
	if _, err := a.ensureFolder(protonmail.SnoozedID); err != nil {
		return err
	}
	for _, conv := range conversationIDs {
		ids, err := a.inFolder(ctx, conv, protonmail.InboxID)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			continue
		}
		// The time first: a message moved away without it would not return.
		if err := a.updateLocal(func(st *localState) { st.Snoozed[conv] = t.Unix() }); err != nil {
			return err
		}
		if err := a.Move(ctx, protonmail.SnoozedID, ids...); err != nil {
			// Some may have been moved before the error: the time stays
			// then, and returning them does no harm.
			if left, lerr := a.inFolder(ctx, conv, protonmail.SnoozedID); lerr == nil && len(left) == 0 {
				_ = a.updateLocal(func(st *localState) { delete(st.Snoozed, conv) })
			}
			return err
		}
	}
	return nil
}

// Unsnooze returns conversations to the inbox as unread.
func (a *Account) Unsnooze(ctx context.Context, conversationIDs []string) error {
	for _, conv := range conversationIDs {
		ids, err := a.inFolder(ctx, conv, protonmail.SnoozedID)
		if err != nil {
			return err // still planned: tried again later
		}
		if len(ids) > 0 {
			if err := a.Move(ctx, protonmail.InboxID, ids...); err != nil {
				return err
			}
			// Moved messages get new IDs; mark the newest inbox copies unread.
			if back, _ := a.inFolder(ctx, conv, protonmail.InboxID); len(back) > 0 {
				_ = a.MarkUnread(ctx, back...)
			}
		}
		if err := a.updateLocal(func(st *localState) { delete(st.Snoozed, conv) }); err != nil {
			return err
		}
	}
	return nil
}

func (a *Account) SnoozedUntil(conversationID string) time.Time {
	if t := a.loadLocal().Snoozed[conversationID]; t > 0 {
		return time.Unix(t, 0)
	}
	return time.Time{}
}

// schedule stores the message in i18n.T("Scheduled"); Klient sends it at its time.
func (a *Account) schedule(ctx context.Context, d *protonmail.Draft) error {
	if _, err := a.ensureFolder(protonmail.ScheduledID); err != nil {
		return err
	}
	data, err := a.forSelf(d, a.parentMessageID(ctx, d))
	if err != nil {
		return err
	}
	id, err := a.appendTo(protonmail.ScheduledID, data, []imap.Flag{imap.FlagSeen})
	if err != nil {
		return fmt.Errorf(i18n.T("scheduling failed: %w"), err)
	}
	if id == "" {
		return errors.New(i18n.T("the server did not return the ID of the saved message (no UIDPLUS support), so it cannot be scheduled"))
	}
	if err := a.updateLocal(func(st *localState) { st.Scheduled[id] = d.DeliveryTime.Unix() }); err != nil {
		_ = a.deleteIDs(id)
		return err
	}
	if d.ID != "" {
		_ = a.deleteIDs(d.ID)
		d.ID = ""
	}
	return nil
}

// CancelScheduled moves a scheduled message back to Drafts.
func (a *Account) CancelScheduled(ctx context.Context, id string) error {
	if err := a.updateLocal(func(st *localState) { delete(st.Scheduled, id) }); err != nil {
		return err
	}
	if !a.HasFolder(protonmail.DraftsID) {
		return nil
	}
	if err := a.Move(ctx, protonmail.DraftsID, id); err != nil {
		return err
	}
	return nil
}

// localLoop returns snoozed mail and sends scheduled mail when due.
func (a *Account) localLoop(ctx context.Context, onChange func()) {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		a.runDue(ctx, onChange)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (a *Account) runDue(ctx context.Context, onChange func()) {
	if !a.runsDueHere() {
		return // another computer carries out the plan
	}
	st := a.loadLocal()
	now := time.Now().Unix()
	changed := false
	for conv, t := range st.Snoozed {
		if t <= now {
			if err := a.Unsnooze(ctx, []string{conv}); err != nil {
				log.Printf("IMAP %s: returning a snoozed message failed: %v", a.set.Email, err)
				continue
			}
			changed = true
		}
	}
	st = a.loadLocal()
	for id, t := range st.Scheduled {
		if t > now {
			continue
		}
		// Sent by another computer meanwhile (or deleted): the offline cache
		// may still hold a copy, so ask the server, never send twice.
		there, err := a.onServer(ctx, id)
		if err != nil {
			continue // retried on the next tick
		}
		if !there {
			_ = a.updateLocal(func(st *localState) { delete(st.Scheduled, id) })
			a.setDelivered(id, nil)
			changed = true
			continue
		}
		d, _, err := a.OpenDraft(ctx, id)
		if err == nil {
			d.ID = id // Send deletes it from i18n.T("Scheduled") afterwards
			d.Delivered = a.delivered()[id]
			before := len(d.Delivered)
			err = a.Send(ctx, d)
			var de *protonmail.DeliveredError
			if errors.As(err, &de) {
				// Everyone has it: trying again would send it twice.
				log.Printf("IMAP %s: after sending a scheduled message: %v", a.set.Email, err)
				err = nil
			}
			if err != nil && len(d.Delivered) > before {
				a.setDelivered(id, d.Delivered)
			}
		}
		if err != nil {
			log.Printf("IMAP %s: sending a scheduled message failed: %v", a.set.Email, err)
			continue // retried on the next tick
		}
		_ = a.updateLocal(func(st *localState) { delete(st.Scheduled, id) })
		a.setDelivered(id, nil)
		changed = true
	}
	if changed && onChange != nil {
		onChange()
	}
}

// deliveredKey keeps, for scheduled messages that reached only some of the
// recipients, who has them already.
const deliveredKey = "imap-delivered"

func (a *Account) delivered() map[string][]string {
	m := map[string][]string{}
	if a.cache != nil {
		a.cache.Get(deliveredKey, &m)
	}
	return m
}

func (a *Account) setDelivered(id string, addrs []string) {
	if a.cache == nil {
		return
	}
	m := a.delivered()
	if _, known := m[id]; !known && len(addrs) == 0 {
		return
	}
	delete(m, id)
	if len(addrs) > 0 {
		m[id] = addrs
	}
	_ = a.cache.Set(deliveredKey, m)
}

// ---- Gmail labels -------------------------------------------------------------------

// gmailLabel adds or removes a Gmail label. Over IMAP a label is a mailbox:
// copying a message there adds the label (the message stays where it is),
// deleting it from there removes just that label.
func (a *Account) gmailLabel(ctx context.Context, labelID string, on bool, ids []string) error {
	label, err := a.mailboxOf(labelID)
	if err != nil {
		return err
	}
	// With Gmail's extensions a label is set on the message itself, in
	// whichever mailbox it is listed; no copy has to be looked up first.
	groups, err := groupIDs(ids)
	if err != nil {
		return err
	}
	stored := false
	err = a.with(func(c *imapclient.Client) error {
		if !a.gmExt(c) {
			return nil
		}
		stored = true
		op := imap.StoreFlagsDel
		if on {
			op = imap.StoreFlagsAdd
		}
		for mb, uids := range groups {
			if on && mb.mailbox == label {
				continue
			}
			if err := selectBox(c, mb); err != nil {
				return err
			}
			if err := c.StoreGmailLabels(imap.UIDSetNum(uids...), op, []string{label}).Close(); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil || stored {
		return err
	}
	if on {
		groups, err := groupIDs(ids)
		if err != nil {
			return err
		}
		return a.with(func(c *imapclient.Client) error {
			for mb, uids := range groups {
				if mb.mailbox == label {
					continue
				}
				if err := selectBox(c, mb); err != nil {
					return err
				}
				if _, err := c.Copy(imap.UIDSetNum(uids...), label).Wait(); err != nil {
					return err
				}
			}
			return nil
		})
	}
	// Find the copies in the label mailbox by Message-ID.
	var msgIDs []string
	for _, id := range ids {
		if r, err := parseID(id); err == nil && r.mailbox == label {
			msgIDs = append(msgIDs, "") // already the label copy
			continue
		}
		if _, meta, err := a.raw(ctx, id); err == nil && meta.ExternalID != "" {
			msgIDs = append(msgIDs, meta.ExternalID)
		}
	}
	return a.with(func(c *imapclient.Client) error {
		if _, err := c.Select(label, nil).Wait(); err != nil {
			return err
		}
		var uids []imap.UID
		for _, id := range ids {
			if r, err := parseID(id); err == nil && r.mailbox == label {
				uids = append(uids, r.uid)
			}
		}
		for _, mid := range msgIDs {
			if mid == "" {
				continue
			}
			res, err := c.UIDSearch(&imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: "Message-ID", Value: mid}}}, nil).Wait()
			if err != nil {
				return err
			}
			uids = append(uids, res.AllUIDs()...)
		}
		if len(uids) == 0 {
			return nil
		}
		return a.expungeUIDs(c, imap.UIDSetNum(uids...))
	})
}
