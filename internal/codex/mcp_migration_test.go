package codex

import (
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

func TestMCPConfigAndNeighborPreservation(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	const windowsDesktopConfig = "model_reasoning_effort = \"high\"\r\n\r\n" +
		"[marketplaces.openai-bundled]\r\n" +
		"source_type = \"local\"\r\n" +
		"source = '\\\\?\\C:\\Users\\Administrator\\.codex\\.tmp\\bundled-marketplaces\\openai-bundled'\r\n\r\n" +
		"[mcp_servers.node_repl]\r\n" +
		"args = []\r\n" +
		"command = 'C:\\Users\\Administrator\\AppData\\Local\\OpenAI\\Codex\\bin\\node_repl.exe'\r\n\r\n" +
		"[mcp_servers.node_repl.env]\r\n" +
		"CODEX_HOME = 'C:\\Users\\Administrator\\.codex'\r\n\r\n" +
		"[windows]\r\n" +
		"sandbox = \"elevated\"\r\n"
	mustWrite(t, path, windowsDesktopConfig)

	if err := store.apply(home, dir, gateway, "gpt-6.2-sol", "secret-token"); err != nil {
		t.Fatal(err)
	}
	raw := read(t, path)
	if strings.Contains(raw, "developer_instructions") || strings.Contains(raw, "--imagegen") {
		t.Fatalf("unexpected prompt injection in config:\n%s", raw)
	}
	if strings.Contains(raw, "secret-token") {
		t.Fatal("config leaked secret")
	}

	var parsed struct {
		Model      string `toml:"model"`
		Provider   string `toml:"model_provider"`
		MCPServers map[string]struct {
			Command string   `toml:"command"`
			Args    []string `toml:"args"`
			EnvVars []string `toml:"env_vars"`
			Timeout int      `toml:"tool_timeout_sec"`
		} `toml:"mcp_servers"`
		Windows struct {
			Sandbox string `toml:"sandbox"`
		} `toml:"windows"`
	}
	if err := toml.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatal(err)
	}
	exe, _ := store.executable()
	mcp := parsed.MCPServers[providerID]
	if mcp.Command != exe || len(mcp.Args) != 1 || mcp.Args[0] != "--mcp" || mcp.Timeout != 360 || !slices.Equal(mcp.EnvVars, []string{"CODEX_HOME", "KEYDOCK_IMAGE_WORKSPACE"}) {
		t.Fatalf("unexpected MCP server config: %+v", mcp)
	}
	if parsed.MCPServers["node_repl"].Command == "" || parsed.Windows.Sandbox != "elevated" {
		t.Fatal("existing MCP server or Windows sandbox setting lost")
	}

	// Tampering with the managed MCP server is detected by check/restore.
	tampered := strings.Replace(raw, `args = ["--mcp"]`, `args = ["--other"]`, 1)
	mustWrite(t, path, tampered)
	if _, err := store.matchingModel(home, dir, gateway, "secret-token"); !errors.Is(err, conflict) {
		t.Fatalf("expected conflict on MCP check, got %v", err)
	}
	if err := store.restore(home, dir); !errors.Is(err, conflict) {
		t.Fatalf("expected conflict on MCP restore, got %v", err)
	}
	mustWrite(t, path, raw)

	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); got != windowsDesktopConfig {
		t.Fatalf("restore changed original config:\ngot:\n%s\nwant:\n%s", got, windowsDesktopConfig)
	}

	// Applying over a tampered MCP config backs it up and repairs it cleanly.
	if err := store.apply(home, dir, gateway, "gpt-6.2-sol", "secret-token"); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, path, tampered)
	if err := store.apply(home, dir, gateway, "gpt-6.2-sol", "secret-token"); err != nil {
		t.Fatalf("expected apply to back up and repair MCP edit, got %v", err)
	}
	if backups := listBackups(t, home); len(backups) != 3 || read(t, backups[2]) != tampered {
		t.Fatalf("expected backup of tampered MCP config, got %v", backups)
	}
	if !store.matches(home, dir, gateway, "gpt-6.2-sol", "secret-token") {
		t.Fatal("repaired MCP config did not match expected profile")
	}
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	restoredDoc, err := parseSettings([]byte(read(t, path)))
	if err != nil {
		t.Fatal(err)
	}
	origDoc, err := parseSettings([]byte(windowsDesktopConfig))
	if err != nil {
		t.Fatal(err)
	}
	if !sameTOMLValue(origDoc, restoredDoc) {
		t.Fatalf("restored config after recovery differed semantically:\ngot:  %#v\nwant: %#v", restoredDoc, origDoc)
	}
}

func TestInlineMCP(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	const original = "mcp_servers = { existing = { command = 'helper' } }\n"
	mustWrite(t, path, original)
	if err := store.apply(home, dir, gateway, "gpt-6.2-sol", "secret-token"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); !strings.Contains(got, "existing = { command = 'helper' }") || !strings.Contains(got, `--mcp`) {
		t.Fatalf("inline MCP merge failed: %s", got)
	}
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); !strings.Contains(got, "existing = { command = 'helper' }") || strings.Contains(got, providerID) {
		t.Fatalf("inline MCP restore failed: %s", got)
	}

}

func TestReplaceExistingMCPRegistration(t *testing.T) {
	tests := map[string]string{
		"tables": "\ufeff# copy of old config\r\n[mcp_servers.keydock-connect]\r\nurl = 'https://old.example/mcp'\r\nenabled = false\r\n" +
			"[mcp_servers.keydock-connect.http_headers]\r\nold = 'example'\r\n[mcp_servers.neighbor]\r\ncommand = 'keep-this'\r\n",
		"nonfinite values": "[mcp_servers.keydock-connect]\ncommand = 'old'\nfuture_settings = { thresholds = [nan, inf, -inf] }\n" +
			"[mcp_servers.neighbor]\ncommand = 'keep-this'\n",
		"parent table":  "[mcp_servers] # servers\n'keydock-connect'.command = 'old'\n'keydock-connect'.args = ['old-arg']\nneighbor = {command = 'keep-this'}\n",
		"root dotted":   "mcp_servers.keydock-connect.command = 'old'\nmcp_servers.neighbor.command = 'keep-this'\n",
		"inline dotted": "mcp_servers = { keydock-connect.command = 'old', neighbor = { command = 'keep-this' }, keydock-connect.args = ['old-arg'] }\n",
		"inline comments": "mcp_servers = {\nkeydock-connect.command = 'old',\n# Keep the neighbor\nneighbor = { command = 'keep-this' },\n" +
			"keydock-connect.args = ['old-arg'] # retained comment\n}\n",
		"inline trailing comma": "mcp_servers = {\nkeydock-connect.command = 'old',\nneighbor = { command = 'keep-this' }, # kept with trailing comma\n}\n",
		"inline server":         "mcp_servers = { neighbor = { command = 'keep-this' }, keydock-connect = { command = 'old' } }\n",
		"invalid server value":  "[mcp_servers.neighbor]\ncommand = 'keep-this'\n[mcp_servers]\nkeydock-connect = false\n",
	}
	for name, original := range tests {
		t.Run(name, func(t *testing.T) {
			store, home, dir := testStore(t), t.TempDir(), t.TempDir()
			path := filepath.Join(home, "config.toml")
			mustWrite(t, path, original)
			apply := func(base string) {
				t.Helper()
				if err := store.apply(home, dir, base, "gpt-6.2-sol", "secret-token"); err != nil {
					t.Fatal(err)
				}
				active := read(t, path)
				values, err := parseSettings([]byte(active))
				if err != nil {
					t.Fatal(err)
				}
				exe, _ := store.executable()
				server := mcpValues(values)
				if server["command"] != exe || !reflect.DeepEqual(server["args"], []any{"--mcp"}) || len(server) != 4 {
					t.Fatalf("unexpected Connect registration: %v", server)
				}
				if !strings.Contains(active, "command = 'keep-this'") {
					t.Fatal("unrelated MCP setting changed")
				}
				if strings.Contains(original, "# Keep the neighbor") && !strings.Contains(active, "# Keep the neighbor") {
					t.Fatal("unrelated comment removed")
				}
			}
			apply(gateway)
			apply(gateway)
			if err := store.restore(home, dir); err != nil {
				t.Fatal(err)
			}
			if got := read(t, path); got != original {
				t.Fatalf("restore changed original text:\n%s", got)
			}

			apply(gateway)
			base := read(t, path)
			const addition = "[windows]\nsandbox = 'elevated'\n"
			mustWrite(t, path, base+"\n"+addition)
			apply(gateway + "/new")
			if err := store.restore(home, dir); err != nil {
				t.Fatal(err)
			}
			want, err := parseSettings([]byte(original + "\n" + addition))
			if err != nil {
				t.Fatal(err)
			}
			got, err := parseSettings([]byte(read(t, path)))
			if err != nil || !sameTOMLValue(got, want) {
				t.Fatalf("restore lost an original or added setting: got %v, want %v, err %v", got, want, err)
			}
		})
	}
}

func TestV0413ImageInstructionCleanupOnUpgradeAndRestore(t *testing.T) {
	const v0413Injection = "While KeyDock is the active Codex provider, handle image generation and editing requests in the imagegen skill's API CLI mode selected by the user."
	for _, hasUserInstructions := range []bool{false, true} {
		for _, upgradeViaApply := range []bool{true, false} {
			store, home, dir := testStore(t), t.TempDir(), t.TempDir()
			path := filepath.Join(home, "config.toml")
			exe, _ := store.executable()

			var orig string
			var injected string
			var fullInstructions string
			if hasUserInstructions {
				orig = "developer_instructions = 'Keep project rules.'\n"
				injected = "\n\n" + v0413Injection
				fullInstructions = "Keep project rules." + injected
			} else {
				orig = ""
				injected = v0413Injection
				fullInstructions = v0413Injection
			}

			v0413Config := "model = \"gpt-6.2-sol\"\n" +
				"model_provider = \"keydock-connect\"\n" +
				"developer_instructions = " + quoted(fullInstructions) + "\n\n" +
				"[model_providers.keydock-connect]\n" +
				"name = \"KeyDock\"\n" +
				"base_url = " + quoted(gateway) + "\n" +
				"wire_api = \"responses\"\n" +
				"[model_providers.keydock-connect.auth]\n" +
				"command = " + quoted(exe) + "\n" +
				"args = [\"--credential\"]\n"
			mustWrite(t, path, v0413Config)
			initialSnap, err := readSnapshot(path)
			if err != nil {
				t.Fatal(err)
			}
			var origSnap snapshot
			if orig != "" {
				origSnap = snapshot{Present: true, Data: []byte(orig), Mode: 0600}
			}
			legacyState := state{
				Version:  1,
				Home:     home,
				Original: origSnap,
				Active: &revision{
					Digest:            initialSnap.digest(),
					Key:               "old-key",
					BaseURL:           gateway,
					Model:             "gpt-6.2-sol",
					Command:           exe,
					MCP:               false,
					ImageInstructions: injected,
				},
			}
			if err := store.save(dir, &legacyState); err != nil {
				t.Fatal(err)
			}

			// Simulate Codex Desktop adding Windows sandbox & MCP entries after v0.4.13 ran.
			const desktopAdditions = "\n[windows]\nsandbox = \"elevated\"\n\n[mcp_servers.node_repl]\ncommand = 'node_repl.exe'\nargs = []\n"
			mustWrite(t, path, v0413Config+desktopAdditions)

			// v0.4.14 requires resync before reporting ready or serving MCP credentials.
			if store.matches(home, dir, gateway, "gpt-6.2-sol", "old-key") {
				t.Fatal("v0.4.13 profile without MCP reported up to date")
			}
			if _, _, err := store.imageProfile(home, dir); !errors.Is(err, profileMismatch) {
				t.Fatalf("expected profileMismatch before v0.4.14 resync, got %v", err)
			}

			if upgradeViaApply {
				if err := store.apply(home, dir, gateway, "gpt-6.2-sol", "new-key"); err != nil {
					t.Fatalf("upgrade apply failed: %v", err)
				}
				upgraded := read(t, path)
				if strings.Contains(upgraded, v0413Injection) {
					t.Fatalf("v0.4.13 developer_instructions survived upgrade:\n%s", upgraded)
				}
				if hasUserInstructions && !strings.Contains(upgraded, "Keep project rules.") {
					t.Fatalf("user developer_instructions lost during upgrade:\n%s", upgraded)
				}
				if !hasUserInstructions && strings.Contains(upgraded, "developer_instructions") {
					t.Fatalf("empty developer_instructions key remained:\n%s", upgraded)
				}
				if !strings.Contains(upgraded, "[mcp_servers.keydock-connect]") || !strings.Contains(upgraded, `sandbox = "elevated"`) || !strings.Contains(upgraded, "[mcp_servers.node_repl]") {
					t.Fatalf("missing MCP or desktop settings after upgrade:\n%s", upgraded)
				}
				base, key, err := store.imageProfile(home, dir)
				if err != nil || base != gateway || key != "new-key" {
					t.Fatalf("imageProfile after upgrade failed: %v", err)
				}
			}

			if err := store.restore(home, dir); err != nil {
				t.Fatalf("restore failed: %v", err)
			}
			restored := read(t, path)
			if strings.Contains(restored, v0413Injection) || strings.Contains(restored, providerID) {
				t.Fatalf("managed state survived restore:\n%s", restored)
			}
			if hasUserInstructions && !strings.Contains(restored, "Keep project rules.") {
				t.Fatalf("user developer_instructions lost on restore:\n%s", restored)
			}
			if !strings.Contains(restored, `sandbox = "elevated"`) || !strings.Contains(restored, "[mcp_servers.node_repl]") {
				t.Fatalf("desktop additions lost on restore:\n%s", restored)
			}
		}
	}
}

// The first v0.4.14 build registered the image tools without a client timeout.
// Its revision may also have acquired unrelated Codex settings since enrollment.
func TestV0414TimeoutUpgradeAndRestore(t *testing.T) {
	for _, upgrade := range []bool{false, true} {
		store, home, dir := testStore(t), t.TempDir(), t.TempDir()
		path := filepath.Join(home, "config.toml")
		exe, _ := store.executable()
		old := revision{Model: "gpt-6.2-sol", BaseURL: gateway, Key: "old-key", Command: exe}
		oldConfig, err := old.render(nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(oldConfig), "tool_timeout_sec") || !strings.Contains(string(oldConfig), `env_vars = ["CODEX_HOME"]`) {
			t.Fatalf("invalid legacy fixture: %s", oldConfig)
		}
		old.Digest = (snapshot{Present: true, Data: oldConfig, Mode: 0600}).digest()
		if err := store.save(dir, &state{Version: 1, Home: home, Active: &old}); err != nil {
			t.Fatal(err)
		}
		const extra = "\n[windows]\nsandbox = 'elevated'\n"
		mustWrite(t, path, string(oldConfig)+extra)
		if store.matches(home, dir, gateway, old.Model, old.Key) {
			t.Fatal("previous MCP config reported up to date")
		}
		if upgrade {
			if err := store.apply(home, dir, gateway, old.Model, old.Key); err != nil {
				t.Fatal(err)
			}
			got := read(t, path)
			if !strings.Contains(got, "tool_timeout_sec = 360") || !strings.Contains(got, "KEYDOCK_IMAGE_WORKSPACE") || !strings.Contains(got, "sandbox = 'elevated'") {
				t.Fatalf("incorrect migrated config: %s", got)
			}
			if !store.matches(home, dir, gateway, old.Model, old.Key) {
				t.Fatal("migrated profile reported stale")
			}
		}
		if err := store.restore(home, dir); err != nil {
			t.Fatal(err)
		}
		got := read(t, path)
		if strings.Contains(got, providerID) || !strings.Contains(got, "sandbox = 'elevated'") {
			t.Fatalf("restore lost part of the original config: %s", got)
		}
	}
}
