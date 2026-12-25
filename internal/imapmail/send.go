package imapmail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	gomail "github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"
	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"

	"github.com/Imbecile6197/klient/internal/i18n"
	"github.com/Imbecile6197/klient/internal/mimebuild"
	"github.com/Imbecile6197/klient/internal/pgp"
	"github.com/Imbecile6197/klient/internal/pgpmime"
	"github.com/Imbecile6197/klient/internal/protonmail"
)

// content writes the body of a draft as a standalone MIME entity (its own
// Content-Type header + body), ready to be signed or encrypted.
func content(d *protonmail.Draft) ([]byte, error) {
	atts := make([]mimebuild.Attachment, 0, len(d.Attachments))
	for _, att := range d.Attachments {
		atts = append(atts, mimebuild.Attachment{Name: att.Name, MIMEType: att.MIMEType, Data: att.Data})
	}
	return mimebuild.Content(d.Body, d.HTML, atts)
}

// headers are the top-level headers of a message (no Content-Type).
func (a *Account) headers(d *protonmail.Draft, parent parentRef) (gomail.Header, error) {
	var h gomail.Header
	h.SetDate(time.Now())
	if !d.DeliveryTime.IsZero() {
		h.SetDate(d.DeliveryTime) // scheduled: the list shows when it leaves
	}
	h.SetAddressList("From", []*gomail.Address{{Name: a.set.Name, Address: a.set.Email}})
	conv := func(l []*mail.Address) []*gomail.Address {
		out := make([]*gomail.Address, 0, len(l))
		for _, ad := range l {
			out = append(out, &gomail.Address{Name: ad.Name, Address: ad.Address})
		}
		return out
	}
	if len(d.To) > 0 {
		h.SetAddressList("To", conv(d.To))
	}
	if len(d.CC) > 0 {
		h.SetAddressList("Cc", conv(d.CC))
	}
	h.SetSubject(d.Subject)
	_, domain, _ := strings.Cut(a.set.Email, "@")
	if err := h.GenerateMessageIDWithHostname(domain); err != nil {
		return h, err
	}
	if parent.id != "" {
		h.SetMsgIDList("In-Reply-To", []string{parent.id})
		h.SetMsgIDList("References", append(parent.refs, parent.id))
	}
	h.Set("MIME-Version", "1.0")
	h.Set("User-Agent", "Klient")
	if kr, err := pgp.OwnKeyRing(a.set.Email); err == nil {
		if k, err := kr.GetKey(0); err == nil {
			if ac, err := pgpmime.AutocryptHeader(a.set.Email, k); err == nil {
				h.Set("Autocrypt", ac)
			}
		}
	}
	return h, nil
}

// assemble joins top headers with a MIME entity, or with a signed or
// encrypted body of the given Content-Type.
func assemble(h gomail.Header, contentType string, body []byte) ([]byte, error) {
	var buf bytes.Buffer
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}
	var tmp bytes.Buffer
	if err := textproto.WriteHeader(&tmp, h.Header.Header); err != nil {
		return nil, err
	}
	hdr := tmp.Bytes()
	if contentType == "" {
		// body is an entity with its own headers: merge the header blocks.
		hdr = bytes.TrimSuffix(hdr, []byte("\r\n"))
	}
	buf.Write(hdr)
	buf.Write(body)
	return buf.Bytes(), nil
}

// signHeader marks in a stored draft that it is to be signed.
const signHeader = "X-Klient-Sign"

// ownHeaders are the headers of a copy only the user sees (a draft, a
// scheduled message): with the hidden recipients and what Klient needs to
// send it later. They never go into a message that is sent.
func (a *Account) ownHeaders(d *protonmail.Draft, parent parentRef) (gomail.Header, error) {
	h, err := a.headers(d, parent)
	if err != nil {
		return h, err
	}
	if len(d.BCC) > 0 {
		l := make([]*gomail.Address, 0, len(d.BCC))
		for _, ad := range d.BCC {
			l = append(l, &gomail.Address{Name: ad.Name, Address: ad.Address})
		}
		h.SetAddressList("Bcc", l)
	}
	if d.SignExternal {
		h.Set(signHeader, "yes")
	}
	return h, nil
}

// build creates the RFC 822 message of a draft (stored without encryption).
func (a *Account) build(d *protonmail.Draft, parent parentRef) ([]byte, error) {
	h, err := a.ownHeaders(d, parent)
	if err != nil {
		return nil, err
	}
	entity, err := content(d)
	if err != nil {
		return nil, err
	}
	return assemble(h, "", entity)
}

// parentRef is the Message-ID of the message a draft answers and that
// message's own References, so the reply keeps the whole chain.
type parentRef struct {
	id   string
	refs []string
}

func (a *Account) parentMessageID(ctx context.Context, d *protonmail.Draft) parentRef {
	// What a stored draft says about its thread.
	stored := parentRef{id: d.InReplyTo, refs: d.References}
	if d.ParentID == "" || d.Action == protonmail.ActionForward {
		return stored
	}
	raw, meta, err := a.raw(ctx, d.ParentID)
	if err != nil || meta.ExternalID == "" {
		return stored
	}
	var refs []string
	for _, r := range msgIDRe.FindAllString(headerValue(headerBlock(raw), "References"), -1) {
		refs = append(refs, strings.Trim(r, "<>"))
	}
	return parentRef{id: meta.ExternalID, refs: refs}
}

// appendTo stores a message in a folder and returns its new ID.
func (a *Account) appendTo(folderID string, data []byte, flags []imap.Flag) (string, error) {
	var id string
	err := a.with(func(c *imapclient.Client) error {
		mb, err := a.mailboxOf(folderID)
		if err != nil {
			return err
		}
		cmd := c.Append(mb, int64(len(data)), &imap.AppendOptions{Flags: flags, Time: time.Now()})
		if _, err := cmd.Write(data); err != nil {
			return err
		}
		if err := cmd.Close(); err != nil {
			return err
		}
		res, err := cmd.Wait()
		if err != nil {
			return err
		}
		if res != nil && res.UID != 0 {
			id = makeID(mb, res.UIDValidity, res.UID)
		}
		return nil
	})
	return id, err
}

// SaveDraft stores the draft in the Drafts folder (replacing the previous
// version, since IMAP messages cannot be edited).
// ErrNoDrafts means the mailbox has no Drafts folder (for example Gmail with
// Drafts hidden from IMAP).
var ErrNoDrafts = errors.New(i18n.T("the mailbox has no Drafts folder"))

func (a *Account) SaveDraft(ctx context.Context, d *protonmail.Draft) error {
	if !a.HasFolder(protonmail.DraftsID) && a.StartedOffline() {
		// The folders may be an old copy from the cache: connect and look again.
		_ = a.with(func(*imapclient.Client) error { return nil })
	}
	if !a.HasFolder(protonmail.DraftsID) {
		return ErrNoDrafts
	}
	data, err := a.forSelf(d, a.parentMessageID(ctx, d))
	if err != nil {
		return err
	}
	id, err := a.appendTo(protonmail.DraftsID, data, []imap.Flag{imap.FlagDraft, imap.FlagSeen})
	if err != nil {
		return fmt.Errorf(i18n.T("saving the draft failed: %w"), err)
	}
	if d.ID != "" && d.ID != id {
		_ = a.deleteIDs(d.ID)
	}
	d.ID = id
	for _, att := range d.Attachments {
		att.UploadedID = "" // data stays local; the draft is rewritten on every save
	}
	return nil
}

// Send delivers the message over SMTP and files a copy in Sent. Gmail files
// sent mail by itself, so no copy is added there.
func (a *Account) Send(ctx context.Context, d *protonmail.Draft) error {
	if !d.DeliveryTime.IsZero() {
		return a.schedule(ctx, d)
	}
	out, err := a.prepare(ctx, d, a.parentMessageID(ctx, d))
	if err != nil {
		return fmt.Errorf(i18n.T("preparing the message failed: %w"), err)
	}
	if len(out.keyed) > 0 {
		if err := a.smtpSend(out.keyed, out.encrypted); err != nil {
			return err
		}
	}
	if len(out.clear) > 0 {
		if err := a.smtpSend(out.clear, out.plain); err != nil {
			if len(out.keyed) > 0 {
				d.Delivered = append(d.Delivered, out.keyed...) // not again
				return fmt.Errorf(i18n.T("the encrypted copy was sent, but the other recipients' copy was not: %w"), err)
			}
			return err
		}
	}
	// Gmail files sent mail by itself (only the plain copy would be kept
	// there; that is what its servers received).
	var after error // the message has left: whatever fails now, it is sent
	if a.set.Kind != "gmail" && a.HasFolder(protonmail.SentID) {
		if _, err := a.appendTo(protonmail.SentID, out.sentCopy, []imap.Flag{imap.FlagSeen}); err != nil {
			after = &protonmail.DeliveredError{Err: fmt.Errorf(i18n.T("the message was sent, but saving a copy to Sent failed: %w"), err)}
		}
	}
	if d.ID != "" {
		_ = a.deleteIDs(d.ID)
		d.ID = ""
	}
	if d.ParentID != "" && d.Action != protonmail.ActionForward {
		_ = a.store([]string{d.ParentID}, imap.StoreFlagsAdd, imap.FlagAnswered)
	}
	return after
}

func (a *Account) smtpClient() (*smtp.Client, error) {
	addr := net.JoinHostPort(a.set.SMTPHost, strconv.Itoa(a.set.SMTPPort))
	tc := tlsConfig(a.set.SMTPHost, a.set.SMTPPort, a.trusted())
	var c *smtp.Client
	var err error
	if a.set.SMTPSecurity == "starttls" {
		c, err = smtp.DialStartTLS(addr, tc)
	} else {
		c, err = smtp.DialTLS(addr, tc)
	}
	if err != nil {
		return nil, connErr(err)
	}
	if err := c.Auth(sasl.NewPlainClient("", a.set.Username, a.password)); err != nil {
		c.Close()
		return nil, fmt.Errorf(i18n.T("the SMTP server rejected the login: %w"), err)
	}
	return c, nil
}

func (a *Account) smtpSend(rcpts []string, data []byte) error {
	c, err := a.smtpClient()
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.SendMail(a.set.Email, rcpts, bytes.NewReader(data)); err != nil {
		return fmt.Errorf(i18n.T("sending failed: %w"), err)
	}
	_ = c.Quit() // the server has taken the message over: a lost goodbye is no failure
	return nil
}

// TestSMTP checks the SMTP login (for the account wizard).
func TestSMTP(ctx context.Context, a *Account) error {
	c, err := a.smtpClient()
	if err != nil {
		return err
	}
	return c.Quit()
}

func (a *Account) DeleteDraft(ctx context.Context, id string) error { return a.deleteIDs(id) }

// OpenDraft loads a draft for editing; attachments come with their data.
func (a *Account) OpenDraft(ctx context.Context, id string) (*protonmail.Draft, *protonmail.Message, error) {
	msg, err := a.Get(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if msg.Unreadable {
		// Its text now only says why it cannot be read; that must be
		// neither sent nor saved over the draft.
		return nil, nil, errors.New(msg.Encryption)
	}
	d := &protonmail.Draft{
		ID: id, FromAddressID: "0",
		To: msg.Meta.ToList, CC: msg.Meta.CCList, BCC: msg.Meta.BCCList,
		Subject: msg.Meta.Subject, Body: msg.Text, HTML: msg.HTML,
		SignExternal: len(msg.Headers[signHeader]) > 0,
	}
	ids := func(name string) (out []string) {
		for _, v := range msg.Headers[name] {
			for _, m := range msgIDRe.FindAllString(v, -1) {
				out = append(out, strings.Trim(m, "<>"))
			}
		}
		return out
	}
	if re := ids("In-Reply-To"); len(re) > 0 {
		d.InReplyTo = re[0]
		for _, r := range ids("References") {
			if r != d.InReplyTo { // added again when the draft is written
				d.References = append(d.References, r)
			}
		}
	}
	for _, att := range msg.Attachments {
		if att.ContentID != "" {
			continue
		}
		data := att.InlineData()
		d.Attachments = append(d.Attachments, &protonmail.Outgoing{Name: att.Name, MIMEType: att.MIMEType, Data: data, Size: int64(len(data))})
	}
	return d, msg, nil
}

func (a *Account) ForwardAttachments(ctx context.Context, msg *protonmail.Message) ([]*protonmail.Outgoing, error) {
	var out []*protonmail.Outgoing
	for _, att := range msg.Attachments {
		if att.ContentID != "" {
			continue
		}
		data := att.InlineData()
		out = append(out, &protonmail.Outgoing{Name: att.Name, MIMEType: att.MIMEType, Data: data, Size: int64(len(data))})
	}
	return out, nil
}
