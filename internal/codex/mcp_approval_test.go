package codex

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPPersistedApprovalsSurviveReconnectAndModelChanges(t *testing.T) {
	for _, tc := range []struct {
		name, original string
		inline         bool
	}{
		{"desktop", "[windows]\nsandbox = 'elevated'\n", false},
		{"inline", "mcp_servers = { other = { command = 'example' } }\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, home, stateDir := testStore(t), t.TempDir(), t.TempDir()
			path := filepath.Join(home, "config.toml")
			mustWrite(t, path, tc.original)
			if err := store.apply(home, stateDir, gateway, "initial", "test-key"); err != nil {
				t.Fatal(err)
			}
			cfg := read(t, path)
			if tc.inline {
				cfg = strings.Replace(cfg, "tool_timeout_sec = 360", "tool_timeout_sec = 360.0, tools.generate_image.approval_mode = 'approve', tools.edit_image.approval_mode = 'prompt'", 1)
			} else {
				cfg += "\n[mcp_servers.keydock-connect.tools.generate_image]\napproval_mode = \"approve\"\n[mcp_servers.keydock-connect.tools.edit_image]\napproval_mode = \"prompt\"\n"
			}
			mustWrite(t, path, cfg)
			check := func(key string) {
				t.Helper()
				base, got, err := store.imageProfile(home, stateDir)
				if err != nil || base != gateway || got != key {
					t.Fatalf("profile unavailable: %v", err)
				}
				doc, err := parseSettings([]byte(read(t, path)))
				if err != nil {
					t.Fatal(err)
				}
				tools := map[string]any{
					"generate_image": map[string]any{"approval_mode": "approve"},
					"edit_image":     map[string]any{"approval_mode": "prompt"},
				}
				if !matchesFields(mcpValues(doc), map[string]any{"tools": tools}) {
					t.Fatal("lost tool settings")
				}
			}
			check("test-key")
			if read(t, path) != cfg {
				t.Fatal("resolving image credentials modified the config")
			}
			if err := store.setModel(home, stateDir, gateway, "preferred", "test-key"); err != nil {
				t.Fatal(err)
			}
			check("test-key")
			if err := store.apply(home, stateDir, gateway, "initial", "rotated-key"); err != nil {
				t.Fatal(err)
			}
			check("rotated-key")
			if m, err := store.matchingModel(home, stateDir, gateway, "rotated-key"); err != nil || m != "preferred" {
				t.Fatalf("selected model = %q, %v", m, err)
			}
			if err := store.restore(home, stateDir); err != nil {
				t.Fatal(err)
			}
			restored := read(t, path)
			if strings.Contains(restored, providerID) || !strings.Contains(restored, strings.TrimSpace(tc.original)) {
				t.Fatalf("unexpected restored config: %s", restored)
			}
		})
	}
}

func TestImageProfileOnlyChecksCredentialBinding(t *testing.T) {
	store := testStore(t)
	for _, tc := range []struct {
		name, old, replacement string
		imageAllowed           bool
	}{
		{"changed timeout", "tool_timeout_sec = 360", "tool_timeout_sec = 10.5", true},
		{"changed MCP arguments", "\"--mcp\"", "\"--different\"", true},
		{"only endpoint changed", gateway, "https://elsewhere.example/v1", false},
		{"only credential arguments changed", "\"--credential\"", "\"--different\"", false},
		{"only provider changed", "model_provider = \"keydock-connect\"", "model_provider = \"openai\"", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			subHome, subState := t.TempDir(), t.TempDir()
			subPath := filepath.Join(subHome, "config.toml")
			if err := store.apply(subHome, subState, gateway, "first", "fixture"); err != nil {
				t.Fatal(err)
			}
			cfg := strings.Replace(read(t, subPath), tc.old, tc.replacement, 1)
			mustWrite(t, subPath, cfg)
			base, key, err := store.imageProfile(subHome, subState)
			if tc.imageAllowed {
				if err != nil || base != gateway || key != "fixture" {
					t.Fatalf("unrelated edit affected image credentials: %v", err)
				}
			} else if !errors.Is(err, conflict) || base != "" || key != "" {
				t.Fatalf("changed binding accepted: %v", err)
			}
			if _, err := store.matchingModel(subHome, subState, gateway, "fixture"); !errors.Is(err, conflict) {
				t.Fatalf("expected conflict on read-only check: %v", err)
			}
			if err := store.restore(subHome, subState); !errors.Is(err, conflict) {
				t.Fatalf("expected conflict on restore: %v", err)
			}
			if read(t, subPath) != cfg {
				t.Fatal("conflicting config modified by check or restore")
			}
			if err := store.apply(subHome, subState, gateway, "first", "fixture"); err != nil {
				t.Fatalf("apply should back up and repair modified config: %v", err)
			}
			if backups := listBackups(t, subHome); len(backups) != 1 || read(t, backups[0]) != cfg {
				t.Fatalf("expected exact backup of modified config, got %v", backups)
			}
			if !store.matches(subHome, subState, gateway, "first", "fixture") {
				t.Fatal("repaired config does not match profile")
			}
		})
	}
}

func TestNewCodexFieldsSurviveConfigOperations(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	mustWrite(t, path, "[mcp_servers.other]\ncommand='other'\n")
	if err := store.apply(home, dir, gateway, "first", "key"); err != nil {
		t.Fatal(err)
	}
	// Add an arbitrary nested option under each of the three managed tables.
	const additions = "\n[model_providers.keydock-connect.future]\nmode='new'\n" +
		"[model_providers.keydock-connect.auth.extra]\nsettings=['one','two']\n" +
		"[mcp_servers.keydock-connect.tools.future_tool]\nsetting={future='v2'}\n"
	cfg := read(t, path) + additions
	mustWrite(t, path, cfg)
	if _, _, err := store.imageProfile(home, dir); err != nil {
		t.Fatal(err)
	}
	if err := store.apply(home, dir, gateway, "first", "key"); err != nil {
		t.Fatal(err)
	}
	if read(t, path) != cfg {
		t.Fatal("reconnecting to the same profile rewrote the document")
	}
	if err := store.setModel(home, dir, gateway, "selected", "key"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(read(t, path), additions) {
		t.Fatal("model change lost user settings")
	}
	// Changing to a different enrollment retires its local options, including
	// endpoint-specific headers and approvals.
	base := "https://different.example/v1"
	if err := store.apply(home, dir, base, "first", "key-b"); err != nil {
		t.Fatal(err)
	}
	if cfg := read(t, path); strings.Contains(cfg, "future_tool") || strings.Contains(cfg, "auth.extra") {
		t.Fatalf("extensions carried to another registration: %s", cfg)
	}
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	restored := read(t, path)
	if strings.Contains(restored, "keydock-connect") || !strings.Contains(restored, "[mcp_servers.other]") {
		t.Fatal("wrong registration removed")
	}
}

func TestMCPMigrationPreservesFutureFieldsAndArraysOfTables(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	const original = "[mcp_servers.other]\ncommand='other'\n"
	exe, err := store.executable()
	if err != nil {
		t.Fatal(err)
	}
	old := revision{BaseURL: gateway, Command: exe, Model: "old-model", Key: "old-key"}
	raw, err := old.render([]byte(original), nil)
	if err != nil {
		t.Fatal(err)
	}
	old.Digest = (snapshot{Present: true, Data: raw, Mode: 0600}).digest()
	if err := store.save(dir, &state{Version: 1, Home: home, Active: &old, Original: snapshot{Present: true, Data: []byte(original), Mode: 0600}}); err != nil {
		t.Fatal(err)
	}
	const extra = "\n[model_providers.keydock-connect.future]\nmode='new'\n" +
		"[model_providers.keydock-connect.auth.extra]\nsettings=['one','two']\n" +
		"[[mcp_servers.keydock-connect.tools.unrecognized.future_rules]]\nwhen='first'\n" +
		"[[mcp_servers.keydock-connect.tools.unrecognized.future_rules]]\nwhen='last'\n"
	const otherRule = "\n[[mcp_servers.other.rules]]\nkey='example'\n"
	mustWrite(t, path, string(raw)+extra+otherRule)
	if err := store.apply(home, dir, gateway, "old-model", "renewed"); err != nil {
		t.Fatal(err)
	}
	doc, err := parseSettings([]byte(read(t, path)))
	if err != nil {
		t.Fatal(err)
	}
	want, err := parseSettings([]byte(extra + otherRule))
	if err != nil {
		t.Fatal(err)
	}
	if !matchesFields(providerValues(doc), providerValues(want)) || !matchesFields(mcpValues(doc), mcpValues(want)) {
		t.Fatal("migration lost new settings")
	}
	if mcpValues(doc)["tool_timeout_sec"] != int64(360) {
		t.Fatal("migration did not add the current timeout")
	}
	mustWrite(t, path, read(t, path)+"\n[[mcp_servers.keydock-connect.later_rules]]\nwhen='again'\n")
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	got := read(t, path)
	if strings.Contains(got, providerID) || !strings.Contains(got, strings.TrimSpace(otherRule)) || !strings.Contains(got, strings.TrimSpace(original)) {
		t.Fatalf("incorrect restore: %s", got)
	}
}
