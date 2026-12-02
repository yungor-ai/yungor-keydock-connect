package codex

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestImageProfileFollowsActiveEnrollment(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	const key = "fixture-image-key"
	if err := store.apply(home, dir, gateway, "text-model", key); err != nil {
		t.Fatal(err)
	}
	base, got, err := store.imageProfile(home, dir)
	if err != nil || base != gateway || got != key {
		t.Fatal("image profile did not match the enrolled gateway")
	}
	if _, _, err := store.imageProfile(t.TempDir(), dir); err == nil {
		t.Fatal("unrelated Codex home accepted")
	}
	cfg := filepath.Join(home, "config.toml")
	original := read(t, cfg)
	mustWrite(t, cfg, strings.Replace(original, gateway, "https://elsewhere.example/v1", 1))
	if base, got, err = store.imageProfile(home, dir); err == nil || got != "" || base != "" {
		t.Fatal("image profile returned after the gateway changed")
	}
	mustWrite(t, cfg, original)
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.imageProfile(home, dir); err == nil {
		t.Fatal("restored profile accepted")
	}
}
