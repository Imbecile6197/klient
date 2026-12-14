# Local patches (Klient)

Copy of github.com/emersion/go-imap/v2 @ v2.0.0-beta.8 (MIT, see LICENSE),
without `cmd/`. Used through a `replace` directive in the root go.mod.

Change: Gmail's IMAP extensions (X-GM-EXT-1), which the library does not
support and which cannot be sent through its public API:

- `imap.FetchOptions.GmailMsgID/GmailThreadID/GmailLabels` request
  X-GM-MSGID, X-GM-THRID and X-GM-LABELS; `imapclient` parses them into
  `FetchItemDataGmail*` and `FetchMessageBuffer.Gmail*`.
- `imap.SearchCriteria.GmailRaw/GmailThreadID` send X-GM-RAW and X-GM-THRID.
- `imapclient.Client.StoreGmailLabels` sends STORE ±X-GM-LABELS.

All of it is in `imapclient/gmail.go` plus a few lines in `fetch.go`,
`search.go`, `imapclient/fetch.go` and `imapclient/search.go`.
