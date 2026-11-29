package cache

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/ProtonMail/go-proton-api"
)

func TestCache(t *testing.T) {
	key := make([]byte, 32)
	rand.Read(key)
	path := filepath.Join(t.TempDir(), "cache.db")
	c, err := Open(path, key)
	if err != nil {
		t.Fatal(err)
	}
	m1 := proton.MessageMetadata{ID: "1", ConversationID: "A", Time: 100, Subject: "Tajný předmět", LabelIDs: []string{"0", "5"}}
	m2 := proton.MessageMetadata{ID: "2", ConversationID: "A", Time: 200, Subject: "Druhá", LabelIDs: []string{"7", "5"}}
	if err := c.PutMetadata(m1, m2); err != nil {
		t.Fatal(err)
	}
	if err := c.PutMessage(proton.Message{MessageMetadata: m1, Body: "-----BEGIN PGP MESSAGE-----x"}); err != nil {
		t.Fatal(err)
	}
	inbox, _ := c.List("0", 0, 50)
	if len(inbox) != 1 || inbox[0].Subject != "Tajný předmět" {
		t.Errorf("inbox = %+v", inbox)
	}
	all, _ := c.List("5", 0, 50)
	if len(all) != 2 || all[0].ID != "2" {
		t.Errorf("all mail order wrong: %+v", all)
	}
	conv, _ := c.Conversation("A")
	if len(conv) != 2 || conv[0].ID != "1" {
		t.Errorf("conversation = %+v", conv)
	}
	// Label update keeps the cached body.
	m1.LabelIDs = []string{"6", "5"}
	c.PutMetadata(m1)
	full, ok := c.Message("1")
	if !ok || full.Body != "-----BEGIN PGP MESSAGE-----x" || full.LabelIDs[0] != "6" {
		t.Errorf("full message = %+v %v", full, ok)
	}
	var v []string
	c.Set("labels", []string{"x"})
	if !c.Get("labels", &v) || v[0] != "x" {
		t.Error("kv roundtrip failed")
	}
	c.Close()

	// Nothing sensitive is readable on disk.
	raw, _ := os.ReadFile(path)
	wal, _ := os.ReadFile(path + "-wal")
	for _, secret := range []string{"Tajný předmět", "BEGIN PGP"} {
		if bytes.Contains(raw, []byte(secret)) || bytes.Contains(wal, []byte(secret)) {
			t.Errorf("%q found in plaintext on disk", secret)
		}
	}
	// Wrong key cannot read it.
	bad := make([]byte, 32)
	c2, _ := Open(path, bad)
	if l, _ := c2.List("0", 0, 50); len(l) != 0 {
		t.Error("records readable with a wrong key")
	}
	c2.Close()
}

// A cache sealed with a key that is lost cannot be read with a new key; Remove
// leaves a clean slate and does not mind missing files.
func TestRemove(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	oldKey, newKey := make([]byte, 32), make([]byte, 32)
	rand.Read(oldKey)
	rand.Read(newKey)

	c, err := Open(path, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	c.Set("user", "alice")
	c.PutMetadata(proton.MessageMetadata{ID: "1", Time: 1, LabelIDs: []string{"0"}})
	c.Close()

	// With the new key the old records are dead: not readable, but still there.
	c, err = Open(path, newKey)
	if err != nil {
		t.Fatal(err)
	}
	var user string
	if c.Get("user", &user) {
		t.Fatal("a record sealed with another key was readable")
	}
	c.Close()

	Remove(path)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if _, err := os.Stat(path + suffix); err == nil {
			t.Errorf("%s%s still exists", path, suffix)
		}
	}
	Remove(path) // already gone

	c, err = Open(path, newKey)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if msgs, _ := c.List("0", 0, 50); len(msgs) != 0 {
		t.Errorf("a fresh cache holds %d messages", len(msgs))
	}
	if n, _ := c.Stats(); n != 0 {
		t.Errorf("a fresh cache counts %d messages", n)
	}
}

func TestOpenOrReset(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache.db")
	oldKey, newKey := make([]byte, 32), make([]byte, 32)
	rand.Read(oldKey)
	rand.Read(newKey)

	c, err := Open(path, oldKey)
	if err != nil {
		t.Fatal(err)
	}
	c.Set("user", "alice")
	c.Close()

	// The key was not created now: the cache is kept, and readable.
	c, err = OpenOrReset(path, oldKey, false)
	if err != nil {
		t.Fatal(err)
	}
	var user string
	if !c.Get("user", &user) || user != "alice" {
		t.Fatal("the cache was not kept")
	}
	c.Close()

	// A new key with an old cache file: the old records are dropped.
	c, err = OpenOrReset(path, newKey, true)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.Get("user", &user) {
		t.Error("a record of the old cache survived")
	}
	c.Set("user", "bob")
	if !c.Get("user", &user) || user != "bob" {
		t.Error("the new cache does not work")
	}

	// A new key and no file: nothing to drop.
	fresh := filepath.Join(t.TempDir(), "other.db")
	c2, err := OpenOrReset(fresh, newKey, true)
	if err != nil {
		t.Fatal(err)
	}
	c2.Close()
}
