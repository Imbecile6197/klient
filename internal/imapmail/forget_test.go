package imapmail

import (
	"os"
	"testing"

	"github.com/Imbecile6197/klient/internal/cache"
	"github.com/Imbecile6197/klient/internal/config"
	"github.com/Imbecile6197/klient/internal/secrets"
)

func TestForgetLocal(t *testing.T) {
	secrets.UseMemory()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	set := config.MailServer{Kind: "imap", Email: "Bob@Example.org"}
	id := set.ID() // "imap:bob@example.org"

	if err := secrets.SaveMailPassword(id, "hunter2"); err != nil {
		t.Fatal(err)
	}
	key, created, err := secrets.NewCacheKey(id)
	if err != nil || !created {
		t.Fatalf("cache key: created %v, err %v", created, err)
	}
	c, err := cache.OpenOrReset(cachePathFor(id), key, created)
	if err != nil {
		t.Fatal(err)
	}
	c.Set("imap-roles", map[string]string{"x": "INBOX"})
	c.Close()
	if _, err := os.Stat(cachePathFor(id)); err != nil {
		t.Fatalf("the cache was not created: %v", err)
	}

	if err := ForgetLocal(set); err != nil {
		t.Fatal(err)
	}
	if pw, _ := secrets.LoadMailPassword(id); pw != "" {
		t.Error("the password is still in the keyring")
	}
	if _, err := os.Stat(cachePathFor(id)); err == nil {
		t.Error("the cache file is still there")
	}
	if _, created, _ := secrets.NewCacheKey(id); !created {
		t.Error("the cache key is still in the keyring")
	}

	// Removing what is not there is fine.
	if err := ForgetLocal(config.MailServer{Email: "nobody@example.org"}); err != nil {
		t.Errorf("removing an account that is not there: %v", err)
	}
}
