# Packages the locally built binary (make rpm). Building inside rpmbuild would
# need network access for Go modules and a very long cgo build of the GTK
# bindings, so `make rpm` compiles first and this spec only installs.
%global debug_package %{nil}
%global app_id eu.libormacak.Klient

Name:           klient
Version:        %{klient_version}
Release:        1%{?dist}
Summary:        Mail client with PGP, an AI assistant and an AI spam filter
Summary(cs):    E-mailový klient s PGP, AI asistentem a AI spamfiltrem
Summary(de):    E-Mail-Programm mit PGP, einem KI-Assistenten und einem KI-Spamfilter

License:        GPL-3.0-or-later AND MIT AND MPL-2.0 AND Apache-2.0 AND BSD-3-Clause
URL:            https://github.com/Imbecile6197/klient
Source0:        %{name}-%{version}.tar.gz
ExclusiveArch:  x86_64

BuildRequires:  desktop-file-utils
BuildRequires:  libappstream-glib

# Shared libraries (GTK 4, libadwaita, WebKitGTK) are detected automatically.
# The keyring holds the session and API keys.
Requires:       (gnome-keyring or kwallet or keepassxc)
Requires:       /usr/bin/gio
Requires:       hicolor-icon-theme
# The tray icon is shown by GNOME only with the AppIndicator extension.
Recommends:     gnome-shell-extension-appindicator
# Spell checking while writing (loaded at run time; off without them).
Recommends:     enchant2
Recommends:     hunspell-cs
Recommends:     hunspell-en-US

%description
A GNOME mail client for Proton Mail (directly over its API, without Proton
Bridge), Gmail, Seznam.cz and any IMAP/SMTP mailbox: end-to-end encryption
and PGP/MIME, conversations, safe HTML mail, a rich-text editor, an AI
assistant and an AI-driven spam filter with block lists (cloud providers or a
local model), an encrypted offline cache, rules, undo send and scheduled
sending. In English, Czech and German.

%description -l cs
E-mailový klient pro GNOME pro Proton Mail (přímo přes jeho API, bez Proton
Bridge), Gmail, Seznam.cz a libovolnou schránku IMAP/SMTP: end-to-end
šifrování a PGP/MIME, vlákna, bezpečné HTML zprávy, formátovaný editor, AI
asistent a spamfiltr řízený AI s blocklisty (cloudoví poskytovatelé nebo
lokální model), šifrovaná offline cache, pravidla, zpoždění odeslání
a naplánované odeslání. Česky, anglicky a německy.

%description -l de
Ein E-Mail-Programm für GNOME für Proton Mail (direkt über seine API, ohne
Proton Bridge), Gmail, Seznam.cz und jedes IMAP/SMTP-Postfach:
Ende-zu-Ende-Verschlüsselung und PGP/MIME, Unterhaltungen, sichere
HTML-E-Mails, ein Editor für formatierten Text, ein KI-Assistent und ein
KI-gesteuerter Spamfilter mit Sperrlisten (Cloud-Anbieter oder ein lokales
Modell), ein verschlüsselter Offline-Cache, Regeln, Senden rückgängig machen
und geplantes Senden. Auf Englisch, Tschechisch und Deutsch.

%prep
%setup -q

%install
install -Dm755 klient %{buildroot}%{_bindir}/klient
install -Dm644 %{app_id}.desktop %{buildroot}%{_datadir}/applications/%{app_id}.desktop
install -Dm644 %{app_id}.svg %{buildroot}%{_datadir}/icons/hicolor/scalable/apps/%{app_id}.svg
install -Dm644 %{app_id}-symbolic.svg %{buildroot}%{_datadir}/icons/hicolor/symbolic/apps/%{app_id}-symbolic.svg
install -Dm644 %{app_id}.metainfo.xml %{buildroot}%{_metainfodir}/%{app_id}.metainfo.xml

%check
desktop-file-validate %{buildroot}%{_datadir}/applications/%{app_id}.desktop
appstream-util validate-relax --nonet %{buildroot}%{_metainfodir}/%{app_id}.metainfo.xml

%files
%license LICENSE
%doc README.md
%{_bindir}/klient
%{_datadir}/applications/%{app_id}.desktop
%{_datadir}/icons/hicolor/scalable/apps/%{app_id}.svg
%{_datadir}/icons/hicolor/symbolic/apps/%{app_id}-symbolic.svg
%{_metainfodir}/%{app_id}.metainfo.xml

%changelog
* Thu Dec 31 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.12.15-1
- URLhaus blocklist downloaded from the malware-filter mirror (issue 9)

* Fri Dec 25 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.12.14-1
- No repeated sending when only the copy in Sent could not be saved
- Scheduled mail keeps formatting, Bcc and conversation; snoozed mail returns
- Fixes in drafts, folders, message parts and invitations

* Tue Dec 15 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.12.13-1
- No wait after start on Google Workspace: mail size measured in steps
- Opening another message stops waiting for the one left

* Tue Dec 15 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.12.12-1
- Faster Gmail conversations and unread counts
- Mail size instead of placeholder quota on Google Workspace
- A sent draft no longer reopens; toasts in the message window in front

* Mon Dec 14 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.12.11-1
- Newest message of a conversation on top
- Gmail conversations, labels and search via Gmail's IMAP extensions
- Background work on its own connection; quitting no longer hangs

* Mon Dec 14 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.12.10-1
- A new reply that Gmail has not indexed yet is no longer missing from
  the opened conversation

* Mon Dec 14 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.12.9-1
- HTML mail with heights relative to the window (height="100%", 100vh)
  no longer makes the message view grow until the text floats in empty
  space (Google account notifications)

* Mon Dec 07 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.12.8-1
- A Proton account that cannot be opened stays in the account switcher as
  signed out instead of disappearing (reported by pn-developer); failed
  keyring saves of the session are logged

* Tue Dec 01 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.12.7-1
- Translation fixes: the undo-send countdown had a hard-coded Czech word
  (#8, reported by KaKi87); server fields, contact e-mail field and file
  names translated; decimal comma in Czech and German

* Sun Nov 15 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.12.6-1
- Dark colors for HTML mail in the dark style, with a button for the
  original colors and a switch in Preferences
- Fall back to C.UTF-8 when the C library lacks the user's locale
  (Flatpak crash on start, fix by KaKi87)

* Sat Nov 14 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.12.5-1
- Flatpak from Klient's own signed repository on GitHub Pages; inside it
  the built-in updater is off and autostart uses the Background portal

* Sat Nov 14 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.12.4-1
- Messages such as "a new version is ready" appear in the Preferences window
  while it is open instead of under it
- All Mail has a full envelope icon (the Papirus theme drew it dimmed)

* Fri Nov 13 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.12.3-1
- German interface (po/de.po), help (docs/index.de.html), README.de.md,
  release notes, metainfo, desktop file and demo mode; AI answers in German
- German dates, amounts and spell checking (de_DE + English)
- The catalog test checks every language

* Sun Oct 25 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.12.2-1
- mailto: links handed over as file URIs (mailto:///addr) no longer put a
  slash before the address

* Sun Oct 25 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.12.1-1
- Sync messages are recognised ("[Klient sync]" subject) and never notified
  or listed
- Updater takes the newest release with a package for this system
- Fallback spam verdicts (AI unavailable) are retried after 30 minutes
- Opening: the clicked message is fetched early, marking read in background
- IMAP snooze and scheduled send shared between computers; only one carries
  them out and a scheduled message is checked on the server before sending

* Sun Oct 25 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.12.0-1
- Sync between computers through a folder in the Proton account (spam
  verdicts, sender lists, rules, signatures, AI settings and spending,
  morning overview); one main computer does the AI work
- Tray icon: the envelope turns blue for unread mail instead of a red dot

* Mon Oct 19 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.11.6-1
- IMAP: time limits for connecting, TLS, login, STATUS, SELECT and the start
  of IDLE; the command connection is given up when no data moves for 60 s
- Spam catch-up reads further inbox pages (up to a week back)
- The per-message guard covers rules and the AI label too

* Mon Oct 19 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.11.5-1
- Preferences: offline cache stats and Clear cover all accounts in the
  combined view (it said the cache was not available)

* Mon Oct 19 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.11.4-1
- IMAP watching: the answer to our own "UID n:*" (the newest message) is no
  longer taken for a change; it refreshed the lists without end in 0.11.3

* Mon Oct 19 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.11.3-1
- IMAP watching: time limit for server answers (IDLE end, NOOP, FETCH) and
  IDLE renewed every 10 minutes; a silent connection no longer stops it
- Spam filter sweep every 5 minutes for unread inbox mail without a verdict
- Unsolicited FETCH data is read out; an empty inbox no longer makes the
  watcher skip mail after a reconnect; quitting does not wait for a dead
  connection

* Sat Oct 17 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.11.2-1
- Proton conversations show one copy per Message-ID; actions apply to the
  hidden copies too
- Keyboard selection in the message list opens the conversation
- Toasts, the banner and preference rows show text without markup (errors
  with "<address>" were not shown)
- Spam button has a tooltip from the start

* Fri Oct 16 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.11.1-1
- Unified view: attachments of IMAP messages (no attachment ID) open and
  save instead of failing with "account no longer open"

* Wed Oct 14 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.11.0-1
- AI spending: token usage reported by each provider, stored per day,
  model and task; priced from the providers' price lists; shown in the
  main window with a breakdown dialog; own prices for unknown models

* Thu Oct 08 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.10.4-1
- IMAP auto-empty: skip empty folders, fetch arrival dates by UID
  (servers answering "Bad MSN")
- Tray unread dot follows the folder counts and is updated after opening
  an unread message

* Thu Oct 08 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.10.3-1
- Catch-up on start: unread inbox mail of the last 7 days without a spam
  decision goes through the filter, rules and AI labels (no notifications)

* Tue Oct 06 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.10.2-1
- IMAP conversations show each Message-ID once (Gmail All Mail copies,
  mail to self in Inbox and Sent)

* Mon Oct 05 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.10.1-1
- Morning overview: the day is marked done only after success; retries
  every 5 minutes when offline, gives up after 3 AI failures with a
  notification; notification also when there is no unread mail

* Sun Oct 04 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.10.0-1
- Proton: PGP/MIME (and signed clear MIME) for external recipients, keys
  and settings from Proton contacts
- Inline PGP decryption; protected headers (send optional, receive)
- Contact key store with source, verification, pending key changes,
  weekly WKD refresh; key details dialog and warning in the message
- Send only encrypted option; own key validity, extension, publishing on
  keys.openpgp.org, revocation certificate

* Sun Oct 04 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.9.1-1
- HTML signature: format choice, HTML source with live preview, template,
  opening an .html file; shown as a preview in the composer, sent as HTML
  with a plain-text version

* Sun Oct 04 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.9.0-1
- Spell checking while writing (Enchant loaded at run time, Czech and
  English dictionaries, corrections in the right-click menu)
- OpenPhish matched by whole links, not domains; a link listed on
  OpenPhish or URLhaus always means spam, whatever the AI says
- The status in the sidebar shows the assistant's model too

* Sun Oct 04 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.8.3-1
- IMAP accounts started offline go online when the connection returns
  (banner, folders and list refresh)
- No "no Drafts folder" warning for the safety copy before sending
- Auto-empty no longer uses SEARCH BEFORE (rejected by Seznam)

* Sun Oct 04 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.8.2-1
- Progress while emptying Trash and Spam; Proton empties a whole folder in
  one request (falls back to batches)

* Sun Oct 04 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.8.1-1
- Automatic emptying of Trash and Spam moved to Preferences → General

* Sun Oct 04 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.8.0-1
- All accounts together (combined Inbox, Starred, Sent, Archive, Spam, Trash)
- Outbox: unsent mail is kept and retried after connection failures
- Folder management (create, rename, delete, hide), emptying Trash and Spam
  by hand or automatically after N days
- Buttons in the new-mail notification (read, archive, delete, spam)

* Sat Oct 03 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.7.9-1
- The key test no longer uses the provider's expensive default model;
  switching a role's provider restores the model chosen before
- Every AI request is logged (provider, model, size, time, result)

* Thu Oct 01 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.7.8-1
- The spam filter's reason is always in the interface language (stated
  again after the message for small local models)

* Thu Oct 01 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.7.7-1
- AI summaries, the morning overview and answers about mail are always in
  the interface language (stated in the request after the messages too);
  cached summaries in another language are regenerated

* Wed Sep 30 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.7.6-1
- IMAP/SMTP servers with an untrusted certificate: show it and let the user
  trust that one certificate (pinned by SHA-256 per server); certificate
  errors are no longer reported as the server being unavailable (#1)

* Wed Sep 30 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.7.5-1
- Help opens in its own WebKit window instead of the web browser (a
  sandboxed browser got only one file through the document portal, so the
  language switch and the screenshot failed on Ubuntu)

* Tue Sep 29 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.7.4-1
- New General page in Preferences (language, default email application,
  background mode, autostart, updates), moved out of Messages

* Tue Sep 29 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.7.3-1
- Ubuntu package (.deb for Ubuntu 26.04 LTS and newer, built in a container
  by packaging/deb.sh); the updater installs the package format Klient was
  installed from (dnf or apt)

* Tue Sep 29 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.7.2-1
- Fix messages with a one-line plain-text body shown empty
- Fix Czech date formats in the English interface
- Demo mode (KLIENT_DEMO=1) with made-up mail; screenshots generated from
  it (packaging/screenshots.sh) in README, docs and metainfo

* Tue Sep 29 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.7.1-1
- "What's New" after an update (changes since the last used version), before
  installing an update and in the main menu; release notes are embedded
  from packaging/release-notes

* Tue Sep 29 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.7.0-1
- English and Czech user interface (gettext catalogs in po/, embedded);
  the language follows the system or the Preferences
- AI answers in the interface language
- Documentation and README in English and Czech
- Localized dates, times and plural forms

* Tue Sep 29 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.6.8-1
- Automatic updates from GitHub releases: a new version is downloaded in
  the background, verified by SHA-256 and installed after one click and the
  administrator password (Preferences → Messages → Updates)

* Tue Sep 29 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.6.7-1
- Source code published on GitHub; link in About

* Tue Sep 29 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.6.6-1
- Help (F1, main menu) opens the built-in user documentation

* Mon Sep 28 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.6.5-1
- Sidebar spam-filter status follows model changes and names the provider

* Mon Sep 28 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.6.4-1
- Monochrome panel icon; only the new-mail dot is red
- User documentation in docs/index.html

* Mon Sep 28 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.6.3-1
- Mistral AI (EU servers) as a cloud AI provider with strict JSON schema
- Ministral 3 (3B, 8B) offered for local AI and model comparison

* Mon Sep 28 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.6.2-1
- Gmail: labels as coloured tags (add keeps the message in place, remove
  drops only the label), Gmail-style archive to All Mail, Starred folder,
  "Important" hidden

* Mon Sep 28 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.6.1-1
- Attachments shown as chips at the top of a message (click opens, arrow
  saves)
- The reader no longer jumps back to the top while scrolling; HTML mail
  height is measured from its content

* Mon Sep 28 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.6.0-1
- PGP for Seznam, Gmail and IMAP accounts: own key (create, import, back
  up), PGP/MIME encryption and signatures, WKD, Autocrypt and optional
  keys.openpgp.org lookup; drafts and sent copies encrypted to self
- Used space shown for servers without a quota (Seznam)
- Preferences pages in the same order for every account

* Mon Sep 28 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.5.0-1
- IMAP accounts: conversation threads, snooze and scheduled sending run by
  Klient (folders "Odložené" and "Naplánované"), full References in replies
- The UI no longer waits for IMAP network operations when drawing folders

* Mon Sep 28 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.4.1-1
- Seznam login: guidance for the application password required with
  two-factor authentication; login errors shown in full

* Mon Sep 28 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.4.0-1
- Seznam.cz, Gmail (app password) and any IMAP/SMTP account: automatic
  server discovery, IMAP IDLE, full-text search, drafts, sending with a copy
  in Sent, offline cache, spam filter and AI like for Proton
- Account wizard with service tiles and logos

* Mon Sep 28 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.3.6-1
- Internal: common mail account interface (preparation for Seznam, Gmail
  and IMAP); features the service lacks are hidden
- Service logo next to accounts in the account switcher

* Mon Sep 28 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.3.5-1
- About dialog: author's website and e-mail, updated feature list and
  licences of the new components

* Mon Sep 28 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.3.4-1
- New inbox mail is shown only after the spam filter has judged it
  (switchable; released after 6 minutes at the latest)

* Mon Sep 28 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.3.3-1
- Storage indicator shows the mail quota like Proton's web (Drive counted
  separately on split-storage plans), refreshes every 30 minutes and warns
  in colour when nearly full

* Sun Sep 27 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.3.2-1
- AI summaries and label suggestions are cached (encrypted) per message
- Summaries of new mail are prepared in advance by the local model, only
  on mains power and when the model is idle
- The local model stays loaded for 30 minutes on mains power

* Sun Sep 27 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.3.1-1
- Offer a restart when the package is updated while Klient runs in the
  background

* Sun Sep 27 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.3.0-1
- Local AI via a managed Ollama with an auto-updater (Ollama and models)
- Model comparison on the user's own mail; local-only mode

* Sun Sep 27 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.2.0-1
- Multiple Proton accounts with an account switcher
- Background mode with a tray icon and autostart
- Scheduled send with a countdown; countdown in the undo-send toast
- Snooze, calendar invitations, vacation auto-reply
- Drag and drop of attachments and of messages onto folders
- Attach own public key, import keys from attachments
- AI: ask your mail, automatic labels, morning overview
- Keyboard shortcuts window

* Sun Sep 27 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.1.4-1
- Headers read from the raw header block: unsubscribe works for cached
  messages too; unsubscribe button moved up and highlighted
- Revoked sessions recover automatically from the keyring, otherwise the
  login screen is shown instead of an error

* Sun Sep 27 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.1.3-1
- Own messages show "Odesláno z vašeho účtu" instead of a missing sender key
- Correct Czech plural of attachment counts

* Sun Sep 27 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.1.2-1
- Messages with an attachment and an empty body can be saved and sent
  (draft update sent an unencrypted empty body, rejected by the API)
- Shorter, readable error messages from the Proton API

* Sun Sep 27 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.1.1-1
- Proton contacts are loaded again (empty filter bug); address suggestions
  from contacts and recent correspondents, diacritics-insensitive
- Contacts window: search, write, add, delete; add sender from a message

* Sun Sep 27 2026 Imbecile6197 <Imbecile6197@users.noreply.github.com> - 0.1.0-1
- First test release
