package mailparse

import (
	"net/mail"
	"strings"
	"testing"

	"github.com/Imbecile6197/klient/internal/i18n"
)

func TestHTMLToText(t *testing.T) {
	defer i18n.Set(i18n.Lang())
	i18n.Set("cs")
	src := `<html><head><style>p{color:red}</style><title>x</title></head><body>
<p>Dobrý den,</p><p>klikněte <a href="https://evil.example/login">paypal.com</a> ihned.</p>
<script>alert(1)</script><img src="https://track.example/p.gif" alt="logo"><ul><li>jedna</li><li>dvě</li></ul></body></html>`
	text, links := HTMLToText(src)
	for _, want := range []string{"Dobrý den,", "paypal.com <https://evil.example/login>", "[obrázek: logo]", "• jedna"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	for _, bad := range []string{"alert(1)", "color:red"} {
		if strings.Contains(text, bad) {
			t.Errorf("script/style leaked: %q", bad)
		}
	}
	if len(links) != 1 || links[0] != "https://evil.example/login" {
		t.Errorf("links = %v", links)
	}
}

func TestParseMultipart(t *testing.T) {
	raw := "Content-Type: multipart/mixed; boundary=XX\r\n\r\n" +
		"--XX\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nAhoj, viz https://example.org/doc\r\n" +
		"--XX\r\nContent-Type: application/pdf; name=\"a.pdf\"\r\nContent-Disposition: attachment; filename=\"a.pdf\"\r\n\r\n%PDF-1.4\r\n" +
		"--XX--\r\n"
	b := Parse([]byte(raw), "multipart/mixed")
	if !strings.Contains(b.Text, "Ahoj") {
		t.Errorf("text = %q", b.Text)
	}
	if len(b.Attachments) != 1 || b.Attachments[0].Filename != "a.pdf" {
		t.Errorf("attachments = %+v", b.Attachments)
	}
	if len(b.Links) != 1 || b.Links[0] != "https://example.org/doc" {
		t.Errorf("links = %v", b.Links)
	}
}

func TestDisplayAddress(t *testing.T) {
	cases := map[string]*mail.Address{
		"Libor Macák <jsem@libormacak.eu>": {Name: "Libor Macák", Address: "jsem@libormacak.eu"},
		"Libor Macák <x@y.cz>":             {Name: "=?utf-8?q?Libor_Mac=C3=A1k?=", Address: "x@y.cz"},
		`"Novák, Jan" <jan@x.cz>`:          {Name: "Novák, Jan", Address: "jan@x.cz"},
		"solo@x.cz":                        {Address: "solo@x.cz"},
	}
	for want, a := range cases {
		got := DisplayAddress(a)
		if got != want {
			t.Errorf("DisplayAddress(%+v) = %q, want %q", a, got, want)
		}
		back, err := mail.ParseAddress(got)
		if err != nil || back.Address != a.Address {
			t.Errorf("%q does not parse back: %v", got, err)
		}
	}
}

// Nothing of a message may disappear without a trace.
func TestParseKeepsAllParts(t *testing.T) {
	part := func(h, body string) string { return "--XX\r\n" + h + "\r\n\r\n" + body + "\r\n" }
	mixed := func(parts ...string) Body {
		return Parse([]byte("Content-Type: multipart/mixed; boundary=XX\r\n\r\n"+strings.Join(parts, "")+"--XX--\r\n"), "multipart/mixed")
	}
	// Apple Mail: text, a picture, more text.
	b := mixed(part("Content-Type: text/plain", "before"), part("Content-Type: image/png; name=a.png", "x"), part("Content-Type: text/plain", "after"))
	if !strings.Contains(b.Text, "before") || !strings.Contains(b.Text, "after") {
		t.Errorf("text after the picture lost: %q", b.Text)
	}
	b = mixed(part("Content-Type: text/html", "<p>one</p>"), part("Content-Type: text/html", "<p>two</p>"))
	if !strings.Contains(b.HTML, "two") || !strings.Contains(b.Text, "two") {
		t.Errorf("second HTML part lost: %q", b.HTML)
	}
	// An unknown charset or encoding must not hide the parts after it.
	b = mixed(part("Content-Type: text/plain; charset=x-nonsense", "hello"), part("Content-Type: application/pdf; name=a.pdf", "%PDF"))
	if !strings.Contains(b.Text, "hello") || len(b.Attachments) != 1 {
		t.Errorf("unknown charset: text %q, %d attachments", b.Text, len(b.Attachments))
	}
	// Attachments without a name, and a named text file next to the text.
	b = mixed(part("Content-Type: text/plain", "x"), part("Content-Type: message/rfc822", "Subject: y\r\n\r\nz"), part("Content-Type: text/plain; name=notes.txt", "n"))
	if len(b.Attachments) != 2 {
		t.Errorf("attachments = %+v", b.Attachments)
	}
	if b.Text != "x" {
		t.Errorf("text = %q", b.Text)
	}
	// An empty text version next to HTML.
	b = Parse([]byte("Content-Type: multipart/alternative; boundary=XX\r\n\r\n"+part("Content-Type: text/plain", " ")+part("Content-Type: text/html", "<p>real</p>")+"--XX--\r\n"), "multipart/alternative")
	if !strings.Contains(b.Text, "real") {
		t.Errorf("empty text version used: %q", b.Text)
	}
}

// </head> may be left out in HTML.
func TestHTMLToTextUnclosedHead(t *testing.T) {
	if s, _ := HTMLToText("<html><head><meta charset=utf-8><body><p>Hello</p></body></html>"); s != "Hello" {
		t.Errorf("text = %q", s)
	}
}
