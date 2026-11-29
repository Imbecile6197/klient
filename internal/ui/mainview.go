package ui

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/diamondburned/gotk4-adwaita/pkg/adw"
	"github.com/diamondburned/gotk4/pkg/gio/v2"
	"github.com/diamondburned/gotk4/pkg/glib/v2"
	"github.com/diamondburned/gotk4/pkg/gtk/v4"
	"github.com/diamondburned/gotk4/pkg/pango"

	aipkg "github.com/Imbecile6197/klient/internal/ai"
	"github.com/Imbecile6197/klient/internal/i18n"
	"github.com/Imbecile6197/klient/internal/mailbox"
	"github.com/Imbecile6197/klient/internal/protonmail"
)

const pageSize = 50

type mainView struct {
	a *App

	root  *adw.OverlaySplitView
	inner *adw.NavigationSplitView

	folderList   *gtk.ListBox
	countLabels  map[string]*gtk.Label
	storageBar   *gtk.ProgressBar
	storageLabel *gtk.Label
	unreadOnly   bool
	emptyTitle   *adw.StatusPage
	folders      []protonmail.Folder // system folders followed by user folders/labels
	labels       []protonmail.UserLabel
	filterStatus *gtk.Label
	usageLabel   *gtk.Label

	selecting   bool
	selected    map[int]bool
	checks      []*gtk.CheckButton
	lastToggled int
	selectBtn   *gtk.ToggleButton
	actionBar   *gtk.ActionBar
	selLabel    *gtk.Label
	bulkBtns    []*gtk.Button
	bulkMove    *gtk.MenuButton

	searchBar   *gtk.SearchBar
	searchEntry *gtk.SearchEntry
	searchQuery string

	listTitle *adw.WindowTitle
	listStack *gtk.Stack
	msgList   *gtk.ListBox
	moreBtn   *gtk.Button
	listPage  *adw.NavigationPage
	offline   *adw.Banner
	// An account is signed out; the shown account's session was not saved.
	signedOut *adw.Banner
	unsaved   *adw.Banner

	readerPage   *adw.NavigationPage
	readerStack  *gtk.Stack
	banner       *adw.Banner
	subject      *gtk.Label
	summaryCard  *gtk.Box
	summaryLabel *gtk.Label
	threadBox    *gtk.Box
	actionBtns   []*gtk.Button
	spamBtn      *gtk.Button
	summaryBtn   *gtk.Button
	starBtn      *gtk.Button
	moveBtn      *gtk.MenuButton
	labelBtn     *gtk.MenuButton

	folder  protonmail.Folder
	page    int
	msgs    []protonmail.Summary // raw list as loaded, newest first
	items   []protonmail.Thread  // rows of the list (threads, or single messages)
	thread  *threadState         // conversation open in the reader
	current *protonmail.Message  // newest loaded message of that conversation
	loadSeq int
	pending bool
	// The list is being rebuilt: selection changes are not the user's.
	quietSelect bool
	// A conversation selected with the keyboard opens after a short pause.
	pendingOpen glib.SourceHandle
	bannerFn    func()

	countdowns  []countdownLabel // "za 2 h" labels of scheduled messages
	checking    *gtk.Revealer    // "Kontroluje se N nových zpráv…"
	checkLabel  *gtk.Label
	snoozeBtn   *gtk.MenuButton
	unsnoozeBtn *gtk.Button
	accountBtn  *gtk.MenuButton
	outboxBtn   *gtk.Button
	outboxLabel *gtk.Label
	showHidden  bool // hidden folders are shown (dimmed) for a while
}

func newMainView(a *App) *mainView {
	m := &mainView{a: a}
	m.root = adw.NewOverlaySplitView()
	m.root.SetSidebar(m.buildSidebar())
	m.inner = adw.NewNavigationSplitView()
	m.inner.SetMinSidebarWidth(300)
	m.inner.SetMaxSidebarWidth(440)
	m.inner.SetSidebarWidthFraction(0.38)
	m.listPage = adw.NewNavigationPage(m.buildList(), i18n.T("Messages"))
	m.readerPage = adw.NewNavigationPage(m.buildReader(), i18n.T("Message"))
	m.inner.SetSidebar(m.listPage)
	m.inner.SetContent(m.readerPage)
	m.root.SetContent(m.inner)
	m.updateFilterStatus()
	m.tickCountdowns()
	return m
}

// installBreakpoints collapses the folder sidebar on medium widths and the
// message list/reader split on narrow (phone) widths.
func (m *mainView) installBreakpoints(win *adw.ApplicationWindow) {
	medium := adw.NewBreakpoint(adw.BreakpointConditionParse("max-width: 1000sp"))
	medium.AddSetter(m.root, "collapsed", true)
	narrow := adw.NewBreakpoint(adw.BreakpointConditionParse("max-width: 640sp"))
	narrow.AddSetter(m.root, "collapsed", true)
	narrow.AddSetter(m.inner, "collapsed", true)
	win.AddBreakpoint(medium)
	win.AddBreakpoint(narrow)
}

func (m *mainView) buildSidebar() gtk.Widgetter {
	tv := adw.NewToolbarView()
	hb := adw.NewHeaderBar()
	hb.SetTitleWidget(m.accountSwitcher())
	menu := gtk.NewMenuButton()
	menu.SetIconName("open-menu-symbolic")
	menu.SetTooltipText(i18n.T("Main Menu"))
	menu.SetMenuModel(m.a.primaryMenu())
	menu.SetPrimary(true)
	hb.PackEnd(menu)
	contacts := gtk.NewButtonFromIconName("x-office-address-book-symbolic")
	contacts.SetTooltipText(i18n.T("Contacts"))
	contacts.ConnectClicked(m.a.openContacts)
	contacts.SetVisible(m.a.acc.Caps().Contacts)
	hb.PackEnd(contacts)
	tv.AddTopBar(hb)

	m.folderList = gtk.NewListBox()
	m.folderList.AddCSSClass("navigation-sidebar")
	m.setFolders(nil)
	go func() {
		labels, err := m.a.acc.UserLabels(m.a.ctx)
		if err == nil {
			ui(func() { m.setFolders(labels) })
		}
	}()
	m.folderDropTarget()
	m.folderList.ConnectRowSelected(func(row *gtk.ListBoxRow) {
		if row == nil {
			return
		}
		i := row.Index()
		if i < 0 || i >= len(m.folders) {
			return
		}
		m.stopSearch()
		m.openFolder(m.folders[i])
		if m.root.Collapsed() {
			m.root.SetShowSidebar(false)
		}
	})
	sw := gtk.NewScrolledWindow()
	sw.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	sw.SetChild(m.folderList)
	sw.SetVExpand(true)

	compose := gtk.NewButton()
	cc := adw.NewButtonContent()
	cc.SetIconName("mail-message-new-symbolic")
	cc.SetLabel(i18n.T("New Message"))
	compose.SetChild(cc)
	compose.AddCSSClass("suggested-action")
	compose.AddCSSClass("compose-button")
	compose.SetMarginTop(6)
	compose.SetMarginBottom(6)
	compose.SetMarginStart(12)
	compose.SetMarginEnd(12)
	compose.SetTooltipText(i18n.T("New Message (Ctrl+N)"))
	compose.ConnectClicked(func() { m.a.openCompose(nil) })
	side := gtk.NewBox(gtk.OrientationVertical, 0)
	side.Append(compose)
	side.Append(sw)
	side.Append(m.outboxButton())
	tv.SetContent(side)
	tv.AddCSSClass("sidebar-pane")

	m.storageBar = gtk.NewProgressBar()
	m.storageBar.AddCSSClass("storage-bar")
	m.storageLabel = gtk.NewLabel("")
	m.storageLabel.AddCSSClass("caption")
	m.storageLabel.AddCSSClass("dim-label")
	m.storageLabel.SetXAlign(0)
	storage := gtk.NewBox(gtk.OrientationVertical, 4)
	storage.SetMarginStart(12)
	storage.SetMarginEnd(12)
	storage.SetMarginTop(8)
	storage.Append(m.storageBar)
	storage.Append(m.storageLabel)
	tv.AddBottomBar(storage)
	m.updateStorage()

	m.filterStatus = gtk.NewLabel("")
	m.filterStatus.AddCSSClass("dim-label")
	m.filterStatus.AddCSSClass("caption")
	m.filterStatus.SetWrap(true)
	m.filterStatus.SetXAlign(0)
	m.filterStatus.SetMarginStart(12)
	m.filterStatus.SetMarginEnd(12)
	m.filterStatus.SetMarginTop(8)
	tv.AddBottomBar(m.filterStatus)
	m.usageLabel = m.newUsageLabel()
	tv.AddBottomBar(m.usageLabel)
	m.updateUsage()
	return tv
}

// reloadFolders re-reads the folder list (e.g. after Klient created a
// folder for snoozed or scheduled mail on an IMAP server).
func (m *mainView) reloadFolders() {
	acc := m.a.acc
	go func() {
		labels, err := acc.UserLabels(m.a.ctx)
		ui(func() {
			if err == nil && m.a.mv == m && m.a.acc == acc {
				m.setFolders(labels)
			}
		})
	}()
}

// setFolders rebuilds the sidebar: system folders, then the user's own
// folders and labels from Proton.
func (m *mainView) setFolders(labels []protonmail.UserLabel) {
	selected := ""
	if row := m.folderList.SelectedRow(); row != nil && row.Index() < len(m.folders) {
		selected = m.folders[row.Index()].ID
	}
	clearListBox(m.folderList)
	m.labels = labels
	m.countLabels = map[string]*gtk.Label{}
	m.folders = nil
	caps := m.a.acc.Caps()
	hidden := map[string]bool{}
	for _, id := range m.a.hiddenFolders() {
		hidden[id] = true
	}
	if !m.showHidden {
		labels = slices.DeleteFunc(slices.Clone(labels), func(l protonmail.UserLabel) bool { return hidden[l.ID] })
	}
	for _, f := range protonmail.Folders {
		if (f.ID == protonmail.SnoozedID && !caps.CanSnooze()) || (f.ID == protonmail.ScheduledID && !caps.CanSchedule()) ||
			!m.a.acc.HasFolder(f.ID) {
			continue
		}
		m.folders = append(m.folders, f)
	}
	nSystem := len(m.folders)
	colors := make([]string, len(labels))
	for i, l := range labels {
		icon := "folder-symbolic"
		if !l.Folder {
			icon = "label-dot"
			colors[i] = l.Color
		}
		m.folders = append(m.folders, protonmail.Folder{ID: l.ID, Name: l.Name, Icon: icon})
	}
	setLabelColors(colors)
	for i, f := range m.folders {
		row := gtk.NewBox(gtk.OrientationHorizontal, 12)
		row.SetMarginTop(6)
		row.SetMarginBottom(6)
		row.SetMarginStart(6)
		row.SetMarginEnd(6)
		if f.Icon == "label-dot" {
			dot := gtk.NewBox(gtk.OrientationHorizontal, 0)
			dot.AddCSSClass("label-dot")
			dot.AddCSSClass(fmt.Sprintf("label-color-%d", i-nSystem))
			dot.SetVAlign(gtk.AlignCenter)
			row.Append(dot)
		} else {
			row.Append(gtk.NewImageFromIconName(f.Icon))
		}
		l := gtk.NewLabel(f.Name)
		l.SetXAlign(0)
		l.SetHExpand(true)
		l.SetEllipsize(pango.EllipsizeEnd)
		row.Append(l)
		count := gtk.NewLabel("")
		count.AddCSSClass("count-badge")
		count.SetVisible(false)
		count.SetVAlign(gtk.AlignCenter)
		row.Append(count)
		m.countLabels[f.ID] = count
		if hidden[f.ID] {
			row.AddCSSClass("dim-label")
		}
		m.folderMenu(row, f, hidden[f.ID])
		m.folderList.Append(row)
		if i == nSystem && len(labels) > 0 {
			// Visual gap between system and user folders.
			m.folderList.RowAtIndex(i).SetMarginTop(12)
		}
	}
	for i, f := range m.folders {
		if f.ID == selected {
			m.folderList.SelectRow(m.folderList.RowAtIndex(i))
		}
	}
	m.rebuildOrganizeMenus()
	m.updateCounts()
}

// updateCounts refreshes the unread badges in the sidebar.
func (m *mainView) updateCounts() {
	go func() {
		counts, err := m.a.acc.UnreadCounts(m.a.ctx)
		if err != nil {
			return
		}
		ui(func() {
			// The same numbers drive the dot of the tray icon.
			if m.a.isUnified() {
				for _, s := range m.a.sessions {
					m.a.refreshUnread(s)
				}
			} else if s := m.a.sessionOf(m.a.acc); s != nil {
				s.unread = counts[protonmail.InboxID]
				m.a.updateTrayUnread()
				m.updateAccountBadges()
			}
			for id, l := range m.countLabels {
				n := counts[id]
				// "All mail" and "Sent" counts are not useful as badges.
				if id == protonmail.AllMailID || id == protonmail.SentID || id == protonmail.DraftsID {
					n = 0
				}
				l.SetText(fmt.Sprint(n))
				l.SetVisible(n > 0)
			}
		})
	}()
}

func (m *mainView) updateStorage() {
	st := m.a.acc.Storage()
	if st.Max == 0 {
		m.storageBar.SetVisible(false)
		m.storageLabel.SetVisible(st.Used > 0)
		if st.Used > 0 {
			// The server does not report a limit (e.g. Seznam).
			m.storageLabel.SetText(fmt.Sprintf(i18n.T("%s used"), humanSize(int64(st.Used))))
			m.storageLabel.SetTooltipText(i18n.T("The total size of the messages in the folders; the server does not report a mailbox limit"))
		}
		return
	}
	m.storageBar.SetVisible(true)
	m.storageLabel.SetVisible(true)
	frac := float64(st.Used) / float64(st.Max)
	m.storageBar.SetFraction(min(frac, 1))
	m.storageLabel.SetText(fmt.Sprintf(i18n.T("%s of %s (%.0f %%)"), humanSize(int64(st.Used)), humanSize(int64(st.Max)), frac*100))
	for _, c := range []string{"storage-warning", "storage-full"} {
		m.storageBar.RemoveCSSClass(c)
	}
	switch {
	case frac >= 0.9:
		m.storageBar.AddCSSClass("storage-full")
	case frac >= 0.75:
		m.storageBar.AddCSSClass("storage-warning")
	}
	tip := fmt.Sprintf(i18n.T("Mail takes up %s"), humanSize(int64(st.Mail)))
	if st.Split {
		tip = fmt.Sprintf(i18n.T("Storage for mail, calendar and contacts (without Drive).\nMail: %s\nDrive has its own storage: %s of %s"),
			humanSize(int64(st.Mail)), humanSize(int64(st.Drive)), humanSize(int64(st.DriveMax)))
	} else if st.Drive > 0 {
		tip = fmt.Sprintf(i18n.T("Storage shared by all Proton services.\nMail: %s\nDrive: %s"), humanSize(int64(st.Mail)), humanSize(int64(st.Drive)))
	}
	if !st.Updated.IsZero() {
		tip += "\n" + fmt.Sprintf(i18n.T("Updated %s"), st.Updated.Format(i18n.T("Jan 2 15:04")))
	}
	m.storageBar.SetTooltipText(tip)
	m.storageLabel.SetTooltipText(tip)
}

// rebuildOrganizeMenus fills the reader's "move to" and "labels" menus.
func (m *mainView) rebuildOrganizeMenus() {
	if m.moveBtn == nil {
		return
	}
	move := gio.NewMenu()
	sys := gio.NewMenu()
	for _, f := range []struct{ id, name string }{
		{protonmail.InboxID, i18n.T("Inbox")}, {protonmail.ArchiveID, i18n.T("Archive")},
		{protonmail.SpamID, i18n.T("Spam")}, {protonmail.TrashID, i18n.T("Trash")},
	} {
		sys.AppendItem(gio.NewMenuItem(f.name, "app.move-to::"+f.id))
	}
	move.AppendSection("", sys)
	user := gio.NewMenu()
	labels := gio.NewMenu()
	for _, l := range m.labels {
		if l.Folder {
			user.AppendItem(gio.NewMenuItem(l.Name, "app.move-to::"+l.ID))
		} else {
			labels.AppendItem(gio.NewMenuItem(l.Name, "app.toggle-label::"+l.ID))
		}
	}
	move.AppendSection(i18n.T("My Folders"), user)
	m.moveBtn.SetMenuModel(move)
	m.labelBtn.SetMenuModel(labels)
	m.labelBtn.SetVisible(labels.NItems() > 0)
}

// modelLabel names an AI role's provider and model for the status line.
func modelLabel(provider, model string) string {
	if aipkg.IsLocal(provider) {
		return fmt.Sprintf(i18n.T("local AI (%s, nothing leaves the computer)"), model)
	}
	name := provider
	if p, ok := aipkg.ProviderByID(provider); ok {
		name = p.Name
	}
	return name + ", " + model
}

// listedNames counts the blocklisted domains and pages (links).
func listedNames(domains, urls int) string {
	return fmt.Sprintf(i18n.N("%d domain", "%d domains", domains), domains) + ", " +
		fmt.Sprintf(i18n.N("%d link", "%d links", urls), urls)
}

func (m *mainView) updateFilterStatus() {
	if m.filterStatus == nil {
		return
	}
	nets, domains, urls := m.a.lists.Stats()
	assistant := i18n.T("not set up")
	if m.a.ai.HasAssistant() {
		assistant = modelLabel(m.a.cfg.AssistantProvider, m.a.cfg.AssistantModel)
	}
	ai := i18n.T("AI turned off")
	if m.a.ai.HasSpam() && m.a.cfg.SpamFilterEnabled {
		ai = modelLabel(m.a.cfg.SpamProvider, m.a.cfg.SpamModel)
	} else if m.a.cfg.SpamFilterEnabled {
		ai = i18n.T("blocklists only (AI is not set up)")
	}
	upd := i18n.T("never")
	if !m.a.lists.LastUpdate.IsZero() {
		upd = m.a.lists.LastUpdate.Format(i18n.T("Jan 2 15:04"))
	}
	m.filterStatus.SetText(fmt.Sprintf(i18n.T("AI assistant: %s\nSpam filter: %s\nBlocklists: %s, %s · updated %s"), assistant, ai, fmt.Sprintf(i18n.N("%d network", "%d networks", nets), nets), listedNames(domains, urls), upd))
}

func (m *mainView) buildList() gtk.Widgetter {
	tv := adw.NewToolbarView()
	hb := adw.NewHeaderBar()
	m.listTitle = adw.NewWindowTitle("", "")
	hb.SetTitleWidget(m.listTitle)

	sidebarBtn := gtk.NewToggleButton()
	sidebarBtn.SetIconName("sidebar-show-symbolic")
	sidebarBtn.SetTooltipText(i18n.T("Folders"))
	sidebarBtn.SetActive(m.root.ShowSidebar())
	sidebarBtn.SetVisible(m.root.Collapsed())
	sidebarBtn.ConnectToggled(func() {
		if m.root.ShowSidebar() != sidebarBtn.Active() {
			m.root.SetShowSidebar(sidebarBtn.Active())
		}
	})
	m.root.NotifyProperty("show-sidebar", func() {
		if sidebarBtn.Active() != m.root.ShowSidebar() {
			sidebarBtn.SetActive(m.root.ShowSidebar())
		}
	})
	m.root.NotifyProperty("collapsed", func() { sidebarBtn.SetVisible(m.root.Collapsed()) })
	hb.PackStart(sidebarBtn)

	compose := gtk.NewButtonFromIconName("mail-message-new-symbolic")
	compose.SetTooltipText(i18n.T("New Message (Ctrl+N)"))
	compose.ConnectClicked(func() { m.a.openCompose(nil) })
	hb.PackStart(compose)

	refresh := gtk.NewButtonFromIconName("view-refresh-symbolic")
	refresh.SetTooltipText(i18n.T("Refresh (F5)"))
	refresh.ConnectClicked(func() { m.openFolder(m.folder) })
	hb.PackEnd(refresh)
	unreadBtn := gtk.NewToggleButton()
	unreadBtn.SetIconName("mail-unread-symbolic")
	unreadBtn.SetTooltipText(i18n.T("Unread Only"))
	unreadBtn.ConnectToggled(func() {
		m.unreadOnly = unreadBtn.Active()
		m.rebuildList()
	})
	hb.PackEnd(unreadBtn)
	searchBtn := gtk.NewToggleButton()
	searchBtn.SetIconName("system-search-symbolic")
	searchBtn.SetTooltipText(i18n.T("Search (Ctrl+F)"))
	hb.PackEnd(searchBtn)
	tv.AddTopBar(hb)

	m.searchEntry = gtk.NewSearchEntry()
	m.searchEntry.SetPlaceholderText(i18n.T("Search the subject, sender and recipients"))
	m.searchEntry.SetHExpand(true)
	m.searchBar = gtk.NewSearchBar()
	clampS := adw.NewClamp()
	clampS.SetChild(m.searchEntry)
	m.searchBar.SetChild(clampS)
	m.searchBar.ConnectEntry(m.searchEntry)
	m.searchBar.NotifyProperty("search-mode-enabled", func() {
		on := m.searchBar.SearchMode()
		if searchBtn.Active() != on {
			searchBtn.SetActive(on)
		}
		if !on && m.searchQuery != "" {
			m.searchQuery = ""
			m.openFolder(m.folder)
		}
	})
	searchBtn.ConnectToggled(func() { m.searchBar.SetSearchMode(searchBtn.Active()) })
	m.searchEntry.ConnectActivate(func() { m.runSearch(m.searchEntry.Text()) })
	m.searchEntry.ConnectStopSearch(func() { m.stopSearch() })
	tv.AddTopBar(m.searchBar)
	m.offline = adw.NewBanner(i18n.T("Offline – showing the mail saved in the encrypted cache"))
	tv.AddTopBar(m.offline)
	m.signedOut = adw.NewBanner("")
	m.signedOut.SetUseMarkup(false) // addresses may contain & or <
	m.signedOut.ConnectButtonClicked(func() {
		if len(m.a.dormant) > 0 {
			m.a.activateDormant(m.a.dormant[0])
		}
	})
	tv.AddTopBar(m.signedOut)
	m.unsaved = adw.NewBanner(i18n.T("Signed in, but the session cannot be saved to the keyring. You will have to log in again after restarting."))
	m.unsaved.SetButtonLabel(i18n.T("Retry Saving"))
	m.unsaved.ConnectButtonClicked(m.a.retrySaveShown)
	tv.AddTopBar(m.unsaved)
	m.updateSignedOut()
	m.updateUnsaved()
	cbox := gtk.NewBox(gtk.OrientationHorizontal, 8)
	cbox.AddCSSClass("checking-bar")
	sp := gtk.NewSpinner()
	sp.Start()
	m.checkLabel = gtk.NewLabel("")
	m.checkLabel.SetXAlign(0)
	m.checkLabel.AddCSSClass("caption")
	cbox.Append(sp)
	cbox.Append(m.checkLabel)
	m.checking = gtk.NewRevealer()
	m.checking.SetChild(cbox)
	m.checking.SetTooltipText(i18n.T("New mail appears once the spam filter has judged it (this can be turned off in Preferences → Spam Filter)"))
	tv.AddTopBar(m.checking)

	m.msgList = gtk.NewListBox()
	m.msgList.AddCSSClass("navigation-sidebar")
	m.msgList.ConnectRowActivated(func(row *gtk.ListBoxRow) {
		m.cancelPendingOpen()
		i := row.Index()
		if i < 0 || i >= len(m.items) {
			return
		}
		if m.selecting {
			m.toggleRow(i, false)
			return
		}
		m.openThread(m.items[i])
	})
	// Moving through the list with the arrow keys opens the selected
	// conversation too (after a pause, so passing rows are not opened).
	m.msgList.ConnectRowSelected(func(row *gtk.ListBoxRow) {
		if row == nil || m.quietSelect || m.selecting {
			return
		}
		i := row.Index()
		if i < 0 || i >= len(m.items) || m.isOpen(m.items[i]) {
			return
		}
		m.cancelPendingOpen()
		m.pendingOpen = glib.TimeoutAdd(250, func() bool {
			m.pendingOpen = 0
			if sel := m.msgList.SelectedRow(); sel != nil && sel.Index() == i && i < len(m.items) && !m.isOpen(m.items[i]) {
				m.openThread(m.items[i])
			}
			return false
		})
	})
	m.msgList.SetSelectionMode(gtk.SelectionBrowse)
	m.selected = map[int]bool{}
	m.lastToggled = -1

	m.moreBtn = gtk.NewButtonWithLabel(i18n.T("Load Older Messages"))
	m.moreBtn.AddCSSClass("flat")
	m.moreBtn.SetMarginTop(6)
	m.moreBtn.SetMarginBottom(12)
	m.moreBtn.SetHAlign(gtk.AlignCenter)
	m.moreBtn.ConnectClicked(func() { m.loadPage(m.page + 1) })

	box := gtk.NewBox(gtk.OrientationVertical, 0)
	box.Append(m.msgList)
	box.Append(m.moreBtn)
	sw := gtk.NewScrolledWindow()
	sw.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	sw.SetChild(box)

	empty := adw.NewStatusPage()
	empty.SetIconName("mail-read-symbolic")
	empty.SetTitle(i18n.T("No Messages"))

	m.listStack = gtk.NewStack()
	m.listStack.AddNamed(spinnerBox(), "loading")
	m.listStack.AddNamed(empty, "empty")
	m.listStack.AddNamed(sw, "list")
	tv.SetContent(m.listStack)
	m.buildSelection(tv, hb)
	// Local shortcuts: only while the list has focus, so text fields keep
	// their own Ctrl+A / Escape / Delete.
	localShortcuts(tv, map[string]func(){
		"<Control>a": func() {
			if !m.selecting {
				m.selectBtn.SetActive(true)
			}
			m.selectAll()
		},
		"Escape": m.leaveSelection,
		"Delete": func() { m.moveCurrent(protonmail.TrashID, i18n.T("Moved to Trash")) },
	})
	return tv
}

func spinnerBox() gtk.Widgetter {
	s := gtk.NewSpinner()
	s.SetSizeRequest(32, 32)
	s.SetHAlign(gtk.AlignCenter)
	s.SetVAlign(gtk.AlignCenter)
	s.Start()
	return s
}

func (m *mainView) buildReader() gtk.Widgetter {
	tv := adw.NewToolbarView()
	hb := adw.NewHeaderBar()
	hb.SetShowTitle(false)

	reply := gtk.NewButtonFromIconName("mail-reply-sender-symbolic")
	reply.SetTooltipText(i18n.T("Reply (Ctrl+R)"))
	reply.ConnectClicked(func() { m.reply(protonmail.ActionReply) })
	replyAll := gtk.NewButtonFromIconName("mail-reply-all-symbolic")
	replyAll.SetTooltipText(i18n.T("Reply to All (Ctrl+Shift+R)"))
	replyAll.ConnectClicked(func() { m.reply(protonmail.ActionReplyAll) })
	forward := gtk.NewButtonFromIconName("mail-forward-symbolic")
	forward.SetTooltipText(i18n.T("Forward (Ctrl+L)"))
	forward.ConnectClicked(func() { m.reply(protonmail.ActionForward) })
	m.starBtn = gtk.NewButtonFromIconName("non-starred-symbolic")
	m.starBtn.SetTooltipText(i18n.T("Star (Ctrl+D)"))
	m.starBtn.ConnectClicked(m.toggleStar)
	unread := gtk.NewButtonFromIconName("mail-unread-symbolic")
	unread.SetTooltipText(i18n.T("Mark as Unread (Ctrl+Shift+U)"))
	unread.ConnectClicked(m.markUnread)
	archive := gtk.NewButtonFromIconName("folder-documents-symbolic")
	archive.SetTooltipText(i18n.T("Archive (Ctrl+E)"))
	archive.ConnectClicked(func() { m.moveCurrent(protonmail.ArchiveID, i18n.T("Archived")) })
	m.moveBtn = gtk.NewMenuButton()
	m.moveBtn.SetIconName("folder-open-symbolic")
	m.moveBtn.SetTooltipText(i18n.T("Move to Folder"))
	m.labelBtn = gtk.NewMenuButton()
	m.labelBtn.SetIconName("bookmark-new-symbolic")
	m.labelBtn.SetTooltipText(i18n.T("Labels"))
	m.summaryBtn = gtk.NewButtonWithLabel(i18n.T("Summarize"))
	m.summaryBtn.SetTooltipText(i18n.T("Summarize the message or the whole thread with AI"))
	m.summaryBtn.ConnectClicked(m.summarize)

	m.snoozeBtn = m.snoozeButton()
	m.unsnoozeBtn = gtk.NewButtonFromIconName("mail-send-receive-symbolic")
	m.unsnoozeBtn.SetTooltipText(i18n.T("Return to the Inbox Now"))
	m.unsnoozeBtn.ConnectClicked(m.unsnooze)
	m.unsnoozeBtn.SetVisible(false)

	m.spamBtn = gtk.NewButtonFromIconName("mail-mark-junk-symbolic")
	m.spamBtn.SetTooltipText(i18n.T("Mark as Spam"))
	m.spamBtn.ConnectClicked(m.toggleSpam)

	trash := gtk.NewButtonFromIconName("user-trash-symbolic")
	trash.SetTooltipText(i18n.T("Move to Trash"))
	trash.ConnectClicked(func() { m.moveCurrent(protonmail.TrashID, i18n.T("Moved to Trash")) })

	hb.PackStart(reply)
	hb.PackStart(replyAll)
	hb.PackStart(forward)
	hb.PackStart(m.summaryBtn)
	hb.PackEnd(trash)
	hb.PackEnd(m.spamBtn)
	hb.PackEnd(m.labelBtn)
	hb.PackEnd(m.moveBtn)
	hb.PackEnd(archive)
	hb.PackEnd(m.unsnoozeBtn)
	hb.PackEnd(m.snoozeBtn)
	hb.PackEnd(unread)
	hb.PackEnd(m.starBtn)
	m.actionBtns = []*gtk.Button{reply, replyAll, forward, m.summaryBtn, m.spamBtn, trash, m.starBtn, unread, archive}
	tv.AddTopBar(hb)

	m.banner = adw.NewBanner("")
	m.banner.SetUseMarkup(false) // AI reasons and addresses are plain text
	m.banner.ConnectButtonClicked(func() {
		if m.bannerFn != nil {
			m.bannerFn()
		}
	})
	tv.AddTopBar(m.banner)

	content := gtk.NewBox(gtk.OrientationVertical, 12)
	content.SetMarginTop(18)
	content.SetMarginBottom(24)
	content.SetMarginStart(18)
	content.SetMarginEnd(18)

	label := func(classes ...string) *gtk.Label {
		l := gtk.NewLabel("")
		l.SetXAlign(0)
		l.SetWrap(true)
		l.SetWrapMode(pango.WrapWordChar)
		l.SetSelectable(true)
		for _, c := range classes {
			l.AddCSSClass(c)
		}
		return l
	}
	m.subject = label("title-2")
	content.Append(m.subject)

	m.summaryCard = gtk.NewBox(gtk.OrientationVertical, 6)
	m.summaryCard.AddCSSClass("card")
	m.summaryCard.AddCSSClass("summary-card")
	title := gtk.NewLabel(i18n.T("Summary (AI)"))
	title.AddCSSClass("heading")
	title.SetXAlign(0)
	m.summaryLabel = label()
	for _, w := range []*gtk.Label{title, m.summaryLabel} {
		w.SetMarginStart(12)
		w.SetMarginEnd(12)
	}
	title.SetMarginTop(12)
	m.summaryLabel.SetMarginBottom(12)
	m.summaryCard.Append(title)
	m.summaryCard.Append(m.summaryLabel)
	m.summaryCard.SetVisible(false)
	content.Append(m.summaryCard)

	m.threadBox = gtk.NewBox(gtk.OrientationVertical, 12)
	content.Append(m.threadBox)

	clamp := adw.NewClamp()
	clamp.SetMaximumSize(960)
	clamp.SetChild(content)
	sw := gtk.NewScrolledWindow()
	sw.SetPolicy(gtk.PolicyNever, gtk.PolicyAutomatic)
	// Do not jump to a widget that gets keyboard focus (e.g. after the
	// message list refreshes): that scrolled the reader back to the top.
	vp := gtk.NewViewport(nil, nil)
	vp.SetScrollToFocus(false)
	vp.SetChild(clamp)
	sw.SetChild(vp)

	empty := adw.NewStatusPage()
	empty.SetIconName("mail-read-symbolic")
	empty.SetTitle(i18n.T("No Message Selected"))
	m.emptyTitle = empty

	m.readerStack = gtk.NewStack()
	m.readerStack.AddNamed(empty, "empty")
	m.readerStack.AddNamed(spinnerBox(), "loading")
	m.readerStack.AddNamed(sw, "message")
	tv.SetContent(m.readerStack)
	m.setReaderActions(false)
	m.rebuildOrganizeMenus()
	localShortcuts(tv, map[string]func(){
		"Delete": func() { m.moveCurrent(protonmail.TrashID, i18n.T("Moved to Trash")) },
	})
	return tv
}

func localShortcuts(w gtk.Widgetter, keys map[string]func()) {
	sc := gtk.NewShortcutController()
	for accel, f := range keys {
		f := f
		sc.AddShortcut(gtk.NewShortcut(gtk.NewShortcutTriggerParseString(accel),
			gtk.NewCallbackAction(func(gtk.Widgetter, *glib.Variant) bool { f(); return true })))
	}
	gtk.BaseWidget(w).AddController(sc)
}

func (m *mainView) setReaderActions(on bool) {
	for _, b := range m.actionBtns {
		b.SetSensitive(on)
	}
	if m.moveBtn != nil {
		m.moveBtn.SetSensitive(on)
		m.labelBtn.SetSensitive(on)
		m.snoozeBtn.SetSensitive(on)
		m.unsnoozeBtn.SetSensitive(on)
	}
}

func (m *mainView) selectFolder(i int) {
	m.folderList.SelectRow(m.folderList.RowAtIndex(i))
}

func (m *mainView) openFolder(f protonmail.Folder) {
	m.folder = f
	if m.snoozeBtn != nil {
		m.unsnoozeBtn.SetVisible(f.ID == protonmail.SnoozedID)
		m.snoozeBtn.SetVisible(m.a.acc.Caps().CanSnooze() && f.ID != protonmail.SnoozedID && f.ID != protonmail.ScheduledID &&
			f.ID != protonmail.DraftsID && f.ID != protonmail.SentID)
	}
	m.listTitle.SetTitle(f.Name)
	m.listTitle.SetSubtitle("")
	m.listPage.SetTitle(f.Name)
	m.loadPage(0)
}

func clearListBox(lb *gtk.ListBox) {
	for {
		child := lb.FirstChild()
		if child == nil {
			return
		}
		lb.Remove(child)
	}
}

func (m *mainView) loadPage(page int) {
	m.loadSeq++
	seq, folder := m.loadSeq, m.folder
	if page == 0 {
		m.listStack.SetVisibleChildName("loading")
	}
	m.moreBtn.SetSensitive(false)
	go func() {
		ctx, cancel := context.WithTimeout(m.a.ctx, 60*time.Second)
		defer cancel()
		msgs, err := m.a.acc.List(ctx, folder.ID, page, pageSize)
		ui(func() {
			if seq != m.loadSeq {
				return // a newer load superseded this one
			}
			m.moreBtn.SetSensitive(true)
			if err != nil {
				m.a.toast(i18n.T("Loading the messages failed: ") + err.Error())
				if page == 0 {
					m.listStack.SetVisibleChildName("empty")
				}
				return
			}
			if page == 0 {
				m.msgs = nil
			}
			m.syncOnline()
			m.page = page
			m.msgs = append(m.msgs, msgs...)
			if m.a.isUnified() {
				// Pages of several accounts: keep the whole list in time order.
				mailbox.SortNewestFirst(m.msgs)
			}
			m.rebuildList()
			// The combined view returns a page of every account at once.
			m.moreBtn.SetVisible(len(msgs) >= pageSize)
			unread := 0
			for _, t := range m.items {
				if t.Unread() {
					unread++
				}
			}
			if unread > 0 {
				m.listTitle.SetSubtitle(fmt.Sprintf(i18n.N("%d unread", "%d unread", unread), unread))
			} else {
				m.listTitle.SetSubtitle("")
			}
		})
	}()
}

// updateSignedOut shows or hides the banner about signed-out accounts.
func (m *mainView) updateSignedOut() {
	if m.signedOut == nil {
		return
	}
	text, button := m.a.signedOutBanner()
	if text == "" {
		m.signedOut.SetRevealed(false)
		return
	}
	m.signedOut.SetTitle(text)
	m.signedOut.SetButtonLabel(button)
	m.signedOut.SetRevealed(true)
}

// updateUnsaved shows or hides the banner about a session the keyring refused.
func (m *mainView) updateUnsaved() {
	if m.unsaved != nil {
		m.unsaved.SetRevealed(m.a.unsavedShown() != nil)
	}
}

// syncOnline hides the offline banner once an IMAP account that started
// without a connection is online again, and reads its real folders (the
// cached copy may lack some, such as Drafts). Proton has its own status.
func (m *mainView) syncOnline() {
	if !m.offline.Revealed() || m.a.acc.Kind() == mailbox.KindProton || m.a.acc.StartedOffline() {
		return
	}
	m.offline.SetRevealed(false)
	m.reloadFolders()
}

// scheduleRefresh coalesces bursts of mailbox events into one reload.
func (m *mainView) scheduleRefresh() {
	if m.pending {
		return
	}
	m.pending = true
	glib.TimeoutSecondsAdd(2, func() bool {
		m.pending = false
		if m.page == 0 && m.searchQuery == "" {
			m.loadPage(0)
		}
		m.updateCounts()
		return false
	})
}

func formatTime(unix int64) string {
	t := time.Unix(unix, 0)
	now := time.Now()
	switch {
	case t.YearDay() == now.YearDay() && t.Year() == now.Year():
		return t.Format("15:04")
	case t.Year() == now.Year():
		return t.Format(i18n.T("Jan 2"))
	default:
		return t.Format(i18n.T("Jan 2, 2006"))
	}
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func categoryName(c string) string {
	switch c {
	case "ham":
		return i18n.T("legitimate")
	case "newsletter":
		return "newsletter"
	case "spam":
		return "spam"
	case "phishing":
		return "phishing"
	case "scam":
		return i18n.T("scam")
	case "malware":
		return "malware"
	}
	return c
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f kB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func (m *mainView) saveAttachment(att protonmail.Attachment) {
	dlg := gtk.NewFileDialog()
	dlg.SetInitialName(orDefault(att.Name, "priloha"))
	dlg.Save(context.Background(), m.a.gtkWindow(), func(res gio.AsyncResulter) {
		file, err := dlg.SaveFinish(res)
		if err != nil || file == nil {
			return
		}
		path := file.Path()
		go func() {
			data, err := m.a.acc.AttachmentData(m.a.ctx, att)
			if err == nil {
				err = os.WriteFile(path, data, 0o600)
			}
			ui(func() {
				if err != nil {
					m.a.toast(i18n.T("Saving the attachment failed: ") + err.Error())
					return
				}
				m.a.toast(i18n.T("Attachment saved"))
			})
		}()
	})
}

// scanInbox runs the spam filter over the first page of the inbox for
// messages that have no decision yet.
func (m *mainView) scanInbox() {
	if !m.a.ai.HasSpam() {
		m.a.toastWithAction(i18n.T("The AI spam filter is not set up"), i18n.T("Set Up"), m.a.openPreferences)
		return
	}
	m.a.toast(i18n.T("Checking the inbox…"))
	accs := []mailbox.Account{m.a.acc}
	if m.a.isUnified() {
		accs = m.a.openAccounts()
	}
	go func() {
		moved := 0
		var err error
		for _, acc := range accs {
			var msgs []protonmail.Summary
			if msgs, err = acc.List(m.a.ctx, protonmail.InboxID, 0, pageSize); err != nil {
				break
			}
			for _, s := range msgs {
				if _, mv, e := m.a.filter.ProcessNew(m.a.ctx, acc, s); e == nil && mv {
					moved++
				}
			}
		}
		ui(func() {
			if err != nil {
				m.a.toast(i18n.T("The check failed: ") + err.Error())
				return
			}
			m.a.toast(fmt.Sprintf(i18n.T("Done, moved to spam: %d"), moved))
			m.scheduleRefresh()
		})
	}()
}

func hasLabel(meta protonmail.Summary, id string) bool {
	for _, l := range meta.LabelIDs {
		if l == id {
			return true
		}
	}
	return false
}

func (m *mainView) startSearch() {
	m.searchBar.SetSearchMode(true)
	m.searchEntry.GrabFocus()
}

func (m *mainView) stopSearch() {
	if m.searchBar != nil && m.searchBar.SearchMode() {
		m.searchQuery = ""
		m.searchEntry.SetText("")
		m.searchBar.SetSearchMode(false)
	}
}

// runSearch searches the current folder (the whole mailbox for the Inbox,
// since people usually mean "find that e-mail").
func (m *mainView) runSearch(query string) {
	query = strings.TrimSpace(query)
	if query == "" {
		return
	}
	m.searchQuery = query
	scope := m.folder
	if scope.ID == protonmail.InboxID {
		scope = protonmail.FolderByID(protonmail.AllMailID)
	}
	m.loadSeq++
	seq := m.loadSeq
	m.listStack.SetVisibleChildName("loading")
	m.listTitle.SetTitle(fmt.Sprintf(i18n.T("Search: %s"), query))
	m.listTitle.SetSubtitle(fmt.Sprintf(i18n.T("in %s"), scope.Name))
	m.moreBtn.SetVisible(false)
	go func() {
		ctx, cancel := context.WithTimeout(m.a.ctx, 2*time.Minute)
		defer cancel()
		res, err := m.a.acc.Search(ctx, scope.ID, query, 3000)
		ui(func() {
			if seq != m.loadSeq {
				return
			}
			if err != nil && len(res) == 0 {
				m.a.toast(i18n.T("Search failed: ") + err.Error())
			}
			m.msgs = res
			m.rebuildList()
			m.listTitle.SetSubtitle(fmt.Sprintf(i18n.N("%d result in %s", "%d results in %s", len(res)), len(res), scope.Name))
		})
	}()
}

func (m *mainView) cancelPendingOpen() {
	if m.pendingOpen != 0 {
		glib.SourceRemove(m.pendingOpen)
		m.pendingOpen = 0
	}
}

// isOpen reports whether a list item is the conversation in the reader.
func (m *mainView) isOpen(t protonmail.Thread) bool {
	if m.thread == nil {
		return false
	}
	o := m.thread.item
	return t.Latest.ID == o.Latest.ID || (t.ConversationID != "" && t.ConversationID == o.ConversationID)
}
