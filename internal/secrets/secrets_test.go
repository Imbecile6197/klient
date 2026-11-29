package secrets

import (
	"bytes"
	"testing"
)

func TestNewCacheKey(t *testing.T) {
	UseMemory()
	first, created, err := NewCacheKey("user-1")
	if err != nil || !created || len(first) != 32 {
		t.Fatalf("first call: key %d bytes, created %v, err %v", len(first), created, err)
	}
	again, created, err := NewCacheKey("user-1")
	if err != nil || created || !bytes.Equal(first, again) {
		t.Fatalf("second call must return the same key without creating one (created %v, err %v)", created, err)
	}
	// The plain CacheKey sees the same key.
	if k, err := CacheKey("user-1"); err != nil || !bytes.Equal(k, first) {
		t.Fatalf("CacheKey differs from NewCacheKey: %v", err)
	}
	// The key is gone (another secret manager, a reset keyring): a new one is
	// made, and the caller is told, so it can drop the cache sealed with the
	// old one.
	DeleteCacheKey("user-1")
	fresh, created, err := NewCacheKey("user-1")
	if err != nil || !created || bytes.Equal(fresh, first) {
		t.Fatalf("after deleting: created %v, same key %v, err %v", created, bytes.Equal(fresh, first), err)
	}
	// Other users have their own keys.
	other, _, _ := NewCacheKey("user-2")
	if bytes.Equal(other, fresh) {
		t.Error("two users share a cache key")
	}
}

func TestProtonSession(t *testing.T) {
	UseMemory()
	if s, err := LoadProtonSession("Alice@Proton.me"); s != nil || err != nil {
		t.Fatalf("no session expected, got %+v, %v", s, err)
	}
	want := ProtonSession{Username: "Alice@Proton.me", UserID: "u1", UID: "uid", RefreshToken: "r1", KeyPass: EncodeKeyPass([]byte("k"))}
	if err := SaveProtonSession(want); err != nil {
		t.Fatal(err)
	}
	// The entry name ignores case and spaces around the login name.
	got, err := LoadProtonSession(" alice@proton.me ")
	if err != nil || got == nil || *got != want {
		t.Fatalf("got %+v, %v", got, err)
	}
	if err := DeleteProtonSession("alice@proton.me"); err != nil {
		t.Fatal(err)
	}
	if s, _ := LoadProtonSession("alice@proton.me"); s != nil {
		t.Error("the session is still there after deleting it")
	}
	// Deleting what is not there is not an error.
	if err := DeleteProtonSession("alice@proton.me"); err != nil {
		t.Errorf("deleting a missing session: %v", err)
	}
}

func TestExistingCacheKeyDoesNotCreate(t *testing.T) {
	UseMemory()
	if k, ok := ExistingCacheKey("nobody"); ok || k != nil {
		t.Fatal("a key appeared out of nothing")
	}
	// Looking must not have created one either.
	if _, created, _ := NewCacheKey("nobody"); !created {
		t.Error("ExistingCacheKey created a key")
	}
	k, ok := ExistingCacheKey("nobody")
	if !ok || len(k) != 32 {
		t.Errorf("the key made by NewCacheKey was not found (%d bytes, %v)", len(k), ok)
	}
}
