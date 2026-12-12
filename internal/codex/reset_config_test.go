package codex

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Exercise only the configuration part of a reset, with synthetic encrypted
// state in temporary directories. No credential store or Codex process is used.
func detachTestConfig(t *testing.T, store storage, home, dir string) error {
	t.Helper()
	return underLock(dir, func() error {
		cfg, err := readSnapshot(filepath.Join(home, "config.toml"))
		if err != nil {
			return err
		}
		live, err := parseSettings(cfg.Data)
		if err != nil {
			return err
		}
		return store.detachForReset(home, dir, cfg, live, false)
	})
}

func TestDetachForResetPreservesUnrelatedSettings(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	original := "\ufeff# old settings\r\nmodel_provider = 'custom'\r\nmodel = 'earlier'\r\n" +
		"model_providers = {custom = { name = 'other' }}\r\n" +
		"mcp_servers = {other = {command = 'keep'}}\r\n" +
		"developer_instructions = 'keep me'\r\n"
	mustWrite(t, path, original)
	if err := store.apply(home, dir, gateway, "assigned", "test-key"); err != nil {
		t.Fatal(err)
	}
	// Ordinary restore rejects this edited gateway. Reset must not re-enable
	// the original custom default or drop subsequently added project settings.
	edited := strings.Replace(read(t, path), gateway, gateway+"/changed", 1) +
		"[projects.'new']\r\ntrust_level = 'trusted'\r\n"
	mustWrite(t, path, edited)
	if err := store.restore(home, dir); !errors.Is(err, conflict) {
		t.Fatalf("expected ordinary restore to conflict, got %v", err)
	}
	for range 2 {
		if err := detachTestConfig(t, store, home, dir); err != nil {
			t.Fatal(err)
		}
	}
	got := read(t, path)
	for _, keep := range []string{"\ufeff# old settings\r\n", "custom = { name = 'other' }", "other = {command = 'keep'}",
		"developer_instructions = 'keep me'", "[projects.'new']\r\ntrust_level = 'trusted'"} {
		if !strings.Contains(got, keep) {
			t.Fatalf("lost setting or formatting %q", keep)
		}
	}
	values, err := parseSettings([]byte(got))
	if err != nil || values["model_provider"] != nil || values["model"] != nil || strings.Contains(got, providerID) {
		t.Fatal("did not return to the default provider")
	}
	if _, err := os.Stat(filepath.Join(dir, stateName)); !os.IsNotExist(err) {
		t.Fatal("credential helper state remained")
	}
	backups := listBackups(t, home)
	if len(backups) != 2 || read(t, backups[1]) != edited {
		t.Fatal("expected just one reset backup with the latest bytes")
	}
}

func TestDetachForResetMissingOrUnusableState(t *testing.T) {
	for _, variant := range []string{"missing", "corrupt", "other home"} {
		t.Run(variant, func(t *testing.T) {
			store, home, dir := testStore(t), t.TempDir(), t.TempDir()
			path := filepath.Join(home, "config.toml")
			statePath := filepath.Join(dir, stateName)
			if err := store.apply(home, dir, gateway, "assigned", "test-key"); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(statePath); err != nil {
				t.Fatal(err)
			}
			switch variant {
			case "corrupt":
				mustWrite(t, statePath, "corrupt state")
			case "other home":
				if err := store.apply(t.TempDir(), dir, gateway, "assigned", "another-key"); err != nil {
					t.Fatal(err)
				}
			}
			stateBefore, err := readSnapshot(statePath)
			if err != nil {
				t.Fatal(err)
			}
			before := read(t, path)
			if err := detachTestConfig(t, store, home, dir); err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimSpace(read(t, path)); got != "" {
				t.Fatal("left a KeyDock registration on a managed-only profile")
			}
			if backups := listBackups(t, home); len(backups) != 1 || read(t, backups[0]) != before {
				t.Fatal("no exact backup before reset")
			}
			stateAfter, err := readSnapshot(statePath)
			if err != nil || stateBefore.digest() != stateAfter.digest() {
				t.Fatal("altered unknown or unrelated state")
			}
		})
	}
}

func TestDetachForResetKeepsCustomMCP(t *testing.T) {
	for _, other := range []string{
		"[mcp_servers.keydock-connect]\n# custom server\nurl = 'https://custom.example.test/mcp'\n",
		"mcp_servers = { 'keydock-connect' = { command = 'unrelated', args = ['--mcp'] } }\n",
	} {
		store, home, dir := testStore(t), t.TempDir(), t.TempDir()
		path := filepath.Join(home, "config.toml")
		keep := "model_provider = 'own'\nmodel = 'selected'\n" + other
		mustWrite(t, path, keep+"[model_providers.keydock-connect]\nname = 'KeyDock'\nwire_api = 'responses'\n[model_providers.keydock-connect.auth]\ncommand = 'former-install'\nargs = ['--credential']\n")
		if err := detachTestConfig(t, store, home, dir); err != nil {
			t.Fatal(err)
		}
		if read(t, path) != keep {
			t.Fatal("changed custom MCP or unrelated selection")
		}
	}
}

func TestDetachForResetRejectsUnsafeChanges(t *testing.T) {
	for _, variant := range []string{"invalid TOML", "unrelated type error", "backup failure", "concurrent edit"} {
		t.Run(variant, func(t *testing.T) {
			store, home, dir := testStore(t), t.TempDir(), t.TempDir()
			path := filepath.Join(home, "config.toml")
			if err := store.apply(home, dir, gateway, "assigned", "test-key"); err != nil {
				t.Fatal(err)
			}
			want := read(t, path)
			switch variant {
			case "invalid TOML":
				want += "[broken\n"
			case "unrelated type error":
				want = "developer_instructions = 123\n" + want
			case "backup failure":
				if runtime.GOOS == "windows" || os.Geteuid() == 0 {
					t.Skip("requires a non-root Unix test user")
				}
				defer os.Chmod(home, 0700)
				now := store.now
				store.now = func() time.Time {
					if err := os.Chmod(home, 0500); err != nil {
						t.Fatal(err)
					}
					return now()
				}
			case "concurrent edit":
				want += "# newer edit\n"
				store.now = func() time.Time {
					mustWrite(t, path, want)
					return time.Time{}
				}
			}
			if variant != "concurrent edit" {
				mustWrite(t, path, want)
			}
			if err := detachTestConfig(t, store, home, dir); err == nil {
				t.Fatal("unsafe detach was allowed")
			}
			if read(t, path) != want {
				t.Fatal("overwrote the configuration on failure")
			}
			if key, err := store.credential(dir); err != nil || key != "test-key" {
				t.Fatal("removed a still-active credential helper")
			}
		})
	}
}
