package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Saved configs get the new URLhaus address; everything else stays.
func TestLoadReplacesRetiredFeed(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(ConfigDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"feeds":[
		{"name":"URLhaus (abuse.ch)","url":"https://urlhaus.abuse.ch/downloads/hostfile/","kind":"hostfile","enabled":false},
		{"name":"Mine","url":"https://example.org/list.txt","kind":"domain-list","enabled":true}]}`
	if err := os.WriteFile(filepath.Join(ConfigDir(), "config.json"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := []Feed{
		{Name: "URLhaus (abuse.ch)", URL: urlhausMirror, Kind: "hostfile"},
		{Name: "Mine", URL: "https://example.org/list.txt", Kind: "domain-list", Enabled: true},
	}
	if len(cfg.Feeds) != 2 || cfg.Feeds[0] != want[0] || cfg.Feeds[1] != want[1] {
		t.Fatalf("feeds %+v", cfg.Feeds)
	}
}

func TestDefaultHasNoRetiredFeed(t *testing.T) {
	for _, f := range Default().Feeds {
		if strings.HasPrefix(f.URL, urlhausRetired) {
			t.Error("the retired address is still a default")
		}
	}
}
