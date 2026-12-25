package imapmail

import (
	"context"
	"testing"

	"github.com/Imbecile6197/klient/internal/i18n"
	"github.com/Imbecile6197/klient/internal/protonmail"
)

// The folders Klient creates for snoozed and scheduled mail must be found
// again in every interface language: German ones were not, so after a
// restart they became ordinary folders and Klient made second ones.
func TestLocalFolderNamesAllLanguages(t *testing.T) {
	old := i18n.Lang()
	defer i18n.Set(old)
	for _, lang := range []string{"en", "cs", "de"} {
		i18n.Set(lang)
		for id, name := range map[string]string{protonmail.SnoozedID: i18n.T("Snoozed"), protonmail.ScheduledID: i18n.T("Scheduled")} {
			set, user, _ := startServers(t)
			if err := user.Create(name, nil); err != nil {
				t.Fatal(err)
			}
			acc, err := Open(context.Background(), set, "tajne")
			if err != nil {
				t.Fatal(err)
			}
			if got, err := acc.ensureFolder(id); err != nil || got != name {
				t.Errorf("%s: folder %q not recognised: %q, %v", lang, name, got, err)
			}
			if ls, _ := acc.UserLabels(context.Background()); len(ls) > 0 {
				for _, l := range ls {
					if l.Name == name {
						t.Errorf("%s: %q is listed as the user's folder", lang, name)
					}
				}
			}
			acc.Close()
		}
	}
}

// Of two folders for the same purpose the first is used and the other stays
// visible: it may hold mail.
func TestSecondLocalFolderStaysVisible(t *testing.T) {
	set, user, _ := startServers(t)
	for _, name := range []string{"Snoozed", "Zurückgestellt"} {
		if err := user.Create(name, nil); err != nil {
			t.Fatal(err)
		}
	}
	acc, err := Open(context.Background(), set, "tajne")
	if err != nil {
		t.Fatal(err)
	}
	defer acc.Close()
	used, err := acc.ensureFolder(protonmail.SnoozedID)
	if err != nil {
		t.Fatal(err)
	}
	other := map[string]string{"Snoozed": "Zurückgestellt", "Zurückgestellt": "Snoozed"}[used]
	ls, _ := acc.UserLabels(context.Background())
	for _, l := range ls {
		if l.Name == other {
			return
		}
	}
	t.Fatalf("%q is used, but %q disappeared", used, other)
}
