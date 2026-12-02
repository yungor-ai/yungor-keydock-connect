package codex

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestImageInstructionCommands(t *testing.T) {
	for _, c := range []struct{ platform, executable, shell string }{
		{"darwin", "/Users/Pat's Apps/KeyDock", "'/Users/Pat'\\''s Apps/KeyDock'"},
		{"windows", `C:\Pat's Apps\KeyDock.exe`, `& 'C:\Pat''s Apps\KeyDock.exe'`},
		{"windows", `C:\Pat’s Apps\KeyDock.exe`, `& 'C:\Pat’’s Apps\KeyDock.exe'`},
	} {
		prompt := imageInstructions(c.executable, c.platform)
		for _, operation := range []string{"generate --prompt", "edit --image"} {
			if !strings.Contains(prompt, c.shell+" --imagegen "+operation) {
				t.Fatalf("%s invocation missing for %s", operation, c.platform)
			}
		}
	}
}

func TestMergeImageInstructions(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	const original = "\ufeff# initial\r\n'developer_instructions' = \"\"\"\r\nKeep \\\"quoted\\\" prose.\r\nPreserve \\u007f and literal \\\\n.\r\n\"\"\" # keep\r\n[profiles.mine]\r\ndeveloper_instructions = 'profile only'\r\n"
	mustWrite(t, path, original)
	readInstructions := func() string {
		t.Helper()
		doc, err := parseSettings([]byte(read(t, path)))
		if err != nil {
			t.Fatal(err)
		}
		return doc[instructionsKey].(string)
	}
	user := readInstructions()
	if err := store.apply(home, dir, gateway, "default", "test-key"); err != nil {
		t.Fatal(err)
	}
	exe, _ := store.executable()
	managed := imageInstructions(exe, runtime.GOOS)
	if got := readInstructions(); got != user+"\n\n"+managed {
		t.Fatalf("changed developer instructions: %q", got)
	}
	const later = "\nUser's later addition."
	text := read(t, path)
	mustWrite(t, path, strings.Replace(text, quoted(readInstructions()), quoted(readInstructions()+later), 1))
	if err := store.setModel(home, dir, gateway, "selected", "test-key"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := store.apply(home, dir, gateway, "default", "next-key"); err != nil {
			t.Fatal(err)
		}
		if got := readInstructions(); got != user+later+"\n\n"+managed {
			t.Fatalf("reconnect duplicated or lost text: %q", got)
		}
	}
	moved := filepath.Join(home, "Replacement Helper")
	store.executable = func() (string, error) { return moved, nil }
	if err := store.apply(home, dir, gateway, "default", "next-key"); err != nil {
		t.Fatal(err)
	}
	if got := readInstructions(); got != user+later+"\n\n"+imageInstructions(moved, runtime.GOOS) {
		t.Fatal("launcher path did not change cleanly after reconnect")
	}
	if !store.matches(home, dir, gateway, "selected", "next-key") {
		t.Fatal("relocation lost the selected model")
	}
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	if got := readInstructions(); got != user+later {
		t.Fatalf("restore lost edits: %q", got)
	}
	if got := read(t, path); !strings.Contains(got, "# keep\r\n[profiles.mine]\r\ndeveloper_instructions = 'profile only'") {
		t.Fatal("an unrelated comment or profile setting changed")
	}
}

func TestRestoreInstructionsWithUnrelatedEdits(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	const initial = "developer_instructions = '''\nA user's\nmultiline instructions\n''' # original spelling\n"
	mustWrite(t, path, initial)
	if err := store.apply(home, dir, gateway, "default", "test-key"); err != nil {
		t.Fatal(err)
	}
	const extra = "# new setting\n"
	mustWrite(t, path, extra+read(t, path))
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); !strings.Contains(got, initial) || !strings.Contains(got, extra) {
		t.Fatal("restoration changed original literal or lost unrelated edit")
	}
}

func TestLegacyImageInstructionMigration(t *testing.T) {
	for _, reconnect := range []bool{false, true} {
		store, home, dir := testStore(t), t.TempDir(), t.TempDir()
		path := filepath.Join(home, "config.toml")
		const original = "developer_instructions = 'local policy'\n"
		exe, _ := store.executable()
		const provider = "model_provider = \"keydock-connect\"\n\n[model_providers.keydock-connect]\nname = \"KeyDock\"\nbase_url = \"" + gateway + "\"\nwire_api = \"responses\"\n[model_providers.keydock-connect.auth]\n"
		// v0.4.12 had no image instruction or ownership record.
		old := original + "model = \"assigned\"\n" + provider + "command = " + quoted(exe) + "\nargs = [\"--credential\"]\n"
		mustWrite(t, path, old)
		cfg, err := readSnapshot(path)
		if err != nil {
			t.Fatal(err)
		}
		state := state{Version: 1, Home: home, Original: snapshot{true, []byte(original), 0600}, Active: &revision{Digest: cfg.digest(), BaseURL: gateway, Key: "test-key", Model: "assigned", Command: exe}}
		if err := store.save(dir, &state); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, path, strings.Replace(strings.Replace(old, "'local policy'", "'my changed policy'", 1), `model = "assigned"`, `model = "selected"`, 1))
		if reconnect {
			if err := store.apply(home, dir, gateway, "default", "test-key"); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(read(t, path), "--imagegen generate") || !store.matches(home, dir, gateway, "selected", "test-key") {
				t.Fatal("legacy upgrade lost the preference or missed installation")
			}
		}
		if err := store.restore(home, dir); err != nil {
			t.Fatal(err)
		}
		doc, err := parseSettings([]byte(read(t, path)))
		if err != nil || len(doc) != 1 || doc[instructionsKey] != "my changed policy" {
			t.Fatal("restoring a legacy profile lost a later user edit", err)
		}
	}
}
