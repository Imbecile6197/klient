//go:build probe

package ui

import (
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
)

// A made-up message built like Google's account notifications: a table
// with height="100%" around centred content, no doctype (quirks mode).
const fullHeightMail = `<html><body style="margin:0;padding:0">
<table width="100%" height="100%" style="min-width:348px" border="0" cellspacing="0" cellpadding="0">
<tr height="32" style="height:32px"><td></td></tr>
<tr align="center"><td><div style="border:1px solid #ccc;padding:24px;max-width:500px">
<h2>Example notice</h2><p>Some text of a notification.</p></div></td></tr>
<tr height="32" style="height:32px"><td></td></tr>
</table></body></html>`

const vhMail = `<!DOCTYPE html><html><head><style>.wrap{min-height:100vh;display:flex;align-items:center}</style></head>
<body><div class="wrap"><p>Centred in the viewport.</p></div></body></html>`

const plainMail = `<!DOCTYPE html><html><body><p>One</p><p>Two</p><p>Three</p></body></html>`

func TestHTMLHeightProbe(t *testing.T) {
	app := gtk.NewApplication("eu.libormacak.KlientProbeHeight", gio.ApplicationNonUnique)
	app.ConnectActivate(func() {
		win := gtk.NewApplicationWindow(app)
		win.SetDefaultSize(900, 700)
		box := gtk.NewBox(gtk.OrientationVertical, 0)
		names := []string{"google-like", "100vh", "plain"}
		var views []*gtk.Widget
		for _, doc := range []string{fullHeightMail, vhMail, plainMail} {
			v := newHTMLView(doc, func(string) {}, false)
			box.Append(v)
			views = append(views, gtk.BaseWidget(v))
		}
		sw := gtk.NewScrolledWindow()
		sw.SetChild(box)
		win.SetChild(sw)
		win.Present()
		glib.TimeoutAdd(uint(4*time.Second/time.Millisecond), func() bool {
			for i, v := range views {
				_, h := v.SizeRequest()
				fmt.Fprintf(os.Stderr, "HEIGHT %s: %d\n", names[i], h)
			}
			app.Quit()
			return false
		})
	})
	app.Run(nil)
}
