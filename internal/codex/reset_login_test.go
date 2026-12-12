package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestResetLoginWithoutRestoreBaseline(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	auth := filepath.Join(home, "auth.json")
	const projects = "[projects.'test']\ntrust_level = 'trusted'\n"
	mustWrite(t, path, projects)
	if err := store.apply(home, dir, gateway, "assigned", "fixture-key"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, stateName)); err != nil {
		t.Fatal(err)
	}
	if err := store.restore(home, dir); !errors.Is(err, missingBackup) {
		t.Fatal("expected normal restore to fail without an encrypted baseline")
	}
	mustWrite(t, auth, "synthetic-login")
	keep := []string{filepath.Join(home, "history.jsonl"), filepath.Join(home, ".credentials.json"),
		filepath.Join(home, "auth.json.old"), filepath.Join(dir, "device.bin"), filepath.Join(t.TempDir(), "auth.json")}
	for _, file := range keep {
		mustWrite(t, file, "preserve")
	}
	for range 2 {
		if err := store.resetLogin(t.Context(), home, dir, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Lstat(auth); !os.IsNotExist(err) {
		t.Fatal("active login was not removed")
	}
	if got := read(t, path); strings.Contains(got, providerID) || !strings.Contains(got, projects) {
		t.Fatal("did not preserve unrelated configuration")
	}
	for _, file := range keep {
		if read(t, file) != "preserve" {
			t.Fatal("modified an unrelated file")
		}
	}
	for _, backup := range listBackups(t, home) {
		if strings.Contains(read(t, backup), "synthetic-login") {
			t.Fatal("login backed up")
		}
	}
	if err := store.apply(home, dir, gateway, "assigned", "new-fixture"); err != nil {
		t.Fatalf("could not explicitly reconnect: %v", err)
	}
}

func TestResetLoginDelegatesSystemStore(t *testing.T) {
	for _, backend := range []string{"auto", "keyring"} {
		t.Run(backend, func(t *testing.T) {
			store, home, dir := testStore(t), t.TempDir(), t.TempDir()
			path := filepath.Join(home, "config.toml")
			auth := filepath.Join(home, "auth.json")
			mustWrite(t, path, "cli_auth_credentials_store = '"+backend+"'\n")
			mustWrite(t, auth, "cached-login")
			if err := store.apply(home, dir, gateway, "assigned", "fixture-key"); err != nil {
				t.Fatal(err)
			}
			before := read(t, path)
			if err := store.resetLogin(t.Context(), home, dir, nil); err == nil || read(t, path) != before || read(t, auth) != "cached-login" {
				t.Fatal("missing CLI must fail before changes for a system store")
			}
			attempt := 0
			logout := func(ctx context.Context, target string) error {
				if target != home || ctx.Err() != nil || strings.Contains(read(t, path), providerID) {
					t.Fatal("wrong target or KeyDock still active")
				}
				if _, err := os.Stat(filepath.Join(dir, stateName)); !os.IsNotExist(err) {
					t.Fatal("credential helper not detached")
				}
				attempt++
				switch attempt {
				case 1:
					return errors.New("synthetic private CLI error")
				case 2:
					return nil // A successful exit with a leftover file is not success.
				default:
					return os.Remove(auth)
				}
			}
			for range 2 {
				err := store.resetLogin(t.Context(), home, dir, logout)
				if err == nil || strings.Contains(err.Error(), "private") || read(t, auth) != "cached-login" {
					t.Fatal("logout failure was hidden, exposed private output, or deleted the file")
				}
			}
			if err := store.resetLogin(t.Context(), home, dir, logout); err != nil || attempt != 3 {
				t.Fatalf("failed to retry with the CLI: %v", err)
			}
		})
	}
}

func TestResetLoginFailsClosed(t *testing.T) {
	for _, kind := range []string{"invalid config", "directory", "link", "cancel", "login changed", "relative home"} {
		t.Run(kind, func(t *testing.T) {
			store, home, dir := testStore(t), t.TempDir(), t.TempDir()
			path := filepath.Join(home, "config.toml")
			auth := filepath.Join(home, "auth.json")
			if err := store.apply(home, dir, gateway, "assigned", "fixture-key"); err != nil {
				t.Fatal(err)
			}
			target := home
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			switch kind {
			case "directory":
				if err := os.Mkdir(auth, 0700); err != nil {
					t.Fatal(err)
				}
			case "link":
				other := filepath.Join(t.TempDir(), "unrelated")
				mustWrite(t, other, "other")
				if err := os.Symlink(other, auth); err != nil {
					t.Skip("symlink unavailable")
				}
			default:
				mustWrite(t, auth, "fixture")
			}
			switch kind {
			case "invalid config":
				mustWrite(t, path, "[invalid\n")
			case "cancel":
				cancel()
			case "login changed":
				store.now = func() time.Time {
					mustWrite(t, auth, "new login")
					return time.Now()
				}
			case "relative home":
				target = "."
			}
			before := read(t, path)
			err := store.resetLogin(ctx, target, dir, func(context.Context, string) error {
				t.Fatal("logout invoked on invalid input")
				return nil
			})
			if err == nil {
				t.Fatal("expected rejection")
			}
			if _, err := os.Lstat(auth); err != nil {
				t.Fatal("deleted auth entry")
			}
			if kind == "login changed" {
				if read(t, auth) != "new login" {
					t.Fatal("deleted concurrent login")
				}
			} else if read(t, path) != before {
				t.Fatal("changed configuration during failed preflight")
			}
		})
	}
}

func TestResetLoginFileIsLocal(t *testing.T) {
	for _, setting := range []string{"", "cli_auth_credentials_store = 'file'\n", "cli_auth_credentials_store = 'ephemeral'\n"} {
		store, home, dir := testStore(t), t.TempDir(), t.TempDir()
		path, auth := filepath.Join(home, "config.toml"), filepath.Join(home, "auth.json")
		custom := setting + "[model_providers.keydock-connect]\nname = 'personal'\n"
		mustWrite(t, path, custom)
		mustWrite(t, auth, "fixture")
		if err := store.resetLogin(t.Context(), home, dir, func(context.Context, string) error {
			t.Fatal("file storage should not invoke the CLI")
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(auth); !os.IsNotExist(err) || read(t, path) != custom || len(listBackups(t, home)) != 0 {
			t.Fatal("file-only reset did not preserve a custom provider")
		}
		mustWrite(t, path, "model_provider = 'keydock-connect'\n"+custom)
		mustWrite(t, auth, "fixture")
		if err := store.resetLogin(t.Context(), home, dir, nil); err == nil || read(t, auth) != "fixture" {
			t.Fatal("must refuse ambiguous active provider")
		}
	}
}

func TestResetLoginRejectsAmbiguousHome(t *testing.T) {
	parent, other := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(other, "child"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(other, "child"), filepath.Join(parent, "link")); err != nil {
		t.Skip("symlink unavailable")
	}
	for _, dir := range []string{parent, other} {
		if err := os.Mkdir(filepath.Join(dir, "current"), 0700); err != nil {
			t.Fatal(err)
		}
		mustWrite(t, filepath.Join(dir, "current", "auth.json"), "fixture")
	}
	target := filepath.Join(parent, "link") + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "current"
	if raw, err := os.Stat(target); err != nil {
		t.Skip("OS does not support this path")
	} else if clean, err := os.Stat(filepath.Clean(target)); err == nil && os.SameFile(raw, clean) {
		t.Skip("OS resolves .. lexically")
	}
	if err := testStore(t).resetLogin(t.Context(), target, t.TempDir(), nil); err == nil {
		t.Fatal("accepted ambiguous path")
	}
	for _, dir := range []string{parent, other} {
		if read(t, filepath.Join(dir, "current", "auth.json")) != "fixture" {
			t.Fatal("changed the wrong home")
		}
	}
}

func TestLogoutEnvironment(t *testing.T) {
	env := logoutEnvironment([]string{
		"CODEX_HOME=old", "codex_home=other", "CODEX_REVOKE_TOKEN_URL_OVERRIDE=private",
		"CODEX_REFRESH_TOKEN_URL_OVERRIDE=private", "OPENAI_API_KEY=private", "NODE_OPTIONS=private", "Path=binaries",
	}, "target")
	if strings.Join(env, "|") != "CODEX_HOME=target|Path=binaries" {
		t.Fatal("unsafe logout environment")
	}
}
