package codex

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
)

func testStore(t *testing.T) storage {
	t.Helper()
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "KeyDock Connect.exe")
	return storage{
		seal: func(data []byte) ([]byte, error) {
			nonce := make([]byte, aead.NonceSize())
			if _, err := rand.Read(nonce); err != nil {
				return nil, err
			}
			return aead.Seal(nonce, nonce, data, nil), nil
		},
		open: func(data []byte) ([]byte, error) {
			if len(data) < aead.NonceSize() {
				return nil, errors.New("invalid test ciphertext")
			}
			nonce := data[:aead.NonceSize()]
			return aead.Open(nil, nonce, data[len(nonce):], nil)
		},
		executable: func() (string, error) { return exe, nil },
		now:        func() time.Time { return time.Date(2026, 12, 8, 17, 48, 36, 0, time.UTC) },
	}
}

func listBackups(t *testing.T, home string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(home, backupPrefix+"*"))
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

func mustWrite(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const gateway = "https://gateway.example.test/v1"

func TestConfigLifecycle(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	const previous = "# 原有配置\r\nmodel = 'old-model' # keep\r\n\"model_provider\" = 'elsewhere'\r\n[model_providers.elsewhere]\r\nbase_url = 'https://elsewhere.example.test'\r\n[plugins.special]\r\nenabled = true\r\n"
	mustWrite(t, path, previous)
	authPath := filepath.Join(home, "auth.json")
	mustWrite(t, authPath, "unchanged")
	for i, token := range []string{"sample-key-a", "sample-key-b"} {
		model := []string{"model-a", "model-b"}[i]
		if err := store.apply(home, dir, gateway, model, token); err != nil {
			t.Fatal(err)
		}
		cfg := read(t, path)
		for _, expected := range []string{"# 原有配置\r\n", "# keep\r\n", "[plugins.special]\r\nenabled = true", "[model_providers.elsewhere]", "--credential"} {
			if !strings.Contains(cfg, expected) {
				t.Errorf("missing original or managed setting %q", expected)
			}
		}
		if strings.Contains(cfg, token) || strings.Contains(cfg, "env_key") {
			t.Fatal("config leaked a credential")
		}
		var values struct {
			Model     string
			Provider  string `toml:"model_provider"`
			Providers map[string]struct {
				Base string `toml:"base_url"`
				Wire string `toml:"wire_api"`
				Auth struct {
					Command string
					Args    []string
				}
			} `toml:"model_providers"`
		}
		if err := toml.Unmarshal([]byte(cfg), &values); err != nil {
			t.Fatal(err)
		}
		got := values.Providers[providerID]
		exe, _ := store.executable()
		if values.Provider != providerID || values.Model != model || got.Base != gateway || got.Wire != "responses" || got.Auth.Command != exe || len(got.Auth.Args) != 1 || got.Auth.Args[0] != "--credential" {
			t.Fatal("managed provider settings incorrect")
		}
		key, err := store.credential(dir)
		if err != nil || key != token || !store.configured(home, dir) {
			t.Fatal("selected provider or helper credential incorrect")
		}
		encrypted := read(t, filepath.Join(dir, stateName))
		if strings.Contains(encrypted, token) || strings.Contains(encrypted, "old-model") {
			t.Fatal("unencrypted sensitive state")
		}
	}
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	if read(t, path) != previous || read(t, authPath) != "unchanged" {
		t.Fatal("round-trip lost original bytes")
	}
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := store.credential(dir); err == nil || store.configured(home, dir) {
		t.Fatal("credential remained after restore")
	}
}

func TestNewInstallAndExternalEdit(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	if err := store.apply(home, dir, gateway, "model-a", "sample-key"); err != nil {
		t.Fatal(err)
	}
	managed := read(t, path)
	overlap := strings.Replace(managed, gateway, "https://different.example.test/v1", 1) + "\n# user change\n"
	mustWrite(t, path, overlap)
	if err := store.restore(home, dir); !errors.Is(err, conflict) {
		t.Fatal("expected restore edit protection", err)
	}
	if got := read(t, path); !strings.HasSuffix(got, "# user change\n") {
		t.Fatal("restore overwrote external change")
	}
	if key, err := store.credential(dir); err != nil || key != "sample-key" {
		t.Fatal("unrelated edit broke credential helper")
	}
	if err := store.apply(home, dir, gateway, "other", "other-key"); err != nil {
		t.Fatalf("apply should back up and repair modified config: %v", err)
	}
	backups := listBackups(t, home)
	if len(backups) != 1 || read(t, backups[0]) != overlap {
		t.Fatalf("expected exact backup of modified config, got %v", backups)
	}
	if !store.matches(home, dir, gateway, "other", "other-key") {
		t.Fatal("repaired config does not match target profile")
	}
	if got := read(t, path); !strings.Contains(got, "# user change\n") {
		t.Fatal("repaired config lost user comment")
	}
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); !strings.Contains(got, "# user change\n") || strings.Contains(got, providerID) {
		t.Fatalf("unexpected restored config: %q", got)
	}
}

func TestInlineProviderAndNameCollision(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	original := "model_providers = { other = { name = 'legacy' } } # original\n"
	mustWrite(t, path, original)
	if err := store.apply(home, dir, gateway, "test", "sample-key"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, path), "other = { name = 'legacy' }") {
		t.Fatal("lost existing inline provider")
	}
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	collision := "[model_providers.keydock-connect]\nname = 'user'\n[projects.'/work']\ntrust_level = 'trusted'\n"
	mustWrite(t, path, collision)
	if err := store.apply(home, dir, gateway, "test", "sample-key"); err != nil {
		t.Fatalf("collision should be backed up and repaired: %v", err)
	}
	backups := listBackups(t, home)
	if len(backups) != 2 || read(t, backups[0]) != original || read(t, backups[1]) != collision {
		t.Fatalf("expected both overwritten configurations in history, got %v", backups)
	}
	if !store.matches(home, dir, gateway, "test", "sample-key") || !strings.Contains(read(t, path), "[projects.'/work']") {
		t.Fatal("repaired config did not preserve user project or apply keydock profile")
	}
}

func TestRejectBadInputsAndSecureWriteFailure(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	for _, url := range []string{"http://gateway.example.test", "https://user@host", "https://example.test?token=secret", "https://example.test#", "https://"} {
		if err := store.apply(home, dir, url, "test", "sample"); err == nil {
			t.Fatal("accepted invalid URL")
		}
	}
	if err := store.apply(home, dir, gateway, "model", "first\nsecond"); err == nil {
		t.Fatal("accepted multiline credential")
	}
	store.seal = func([]byte) ([]byte, error) { return nil, errors.New("unavailable") }
	if err := store.apply(home, dir, gateway, "test", "sample"); err == nil {
		t.Fatal("expected encryption failure")
	}
	if _, err := os.Stat(filepath.Join(home, "config.toml")); !os.IsNotExist(err) {
		t.Fatal("partially applied on secure write failure")
	}
}

func TestRecoverAfterFinalStateWriteFails(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	originalSeal := store.seal
	count := 0
	store.seal = func(data []byte) ([]byte, error) {
		count++
		if count == 2 {
			return nil, errors.New("synthetic failure")
		}
		return originalSeal(data)
	}
	if err := store.apply(home, dir, gateway, "test", "sample"); err == nil {
		t.Fatal("expected final state write to fail")
	}
	key, err := store.credential(dir)
	if key != "sample" || err != nil {
		t.Fatal("interrupted write was not recovered", err)
	}
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentSetup(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	var w sync.WaitGroup
	errs := make(chan error, 5)
	for _, candidate := range []string{"aa", "bb", "cc", "dd", "ee"} {
		w.Add(1)
		go func(k string) { defer w.Done(); errs <- store.apply(home, dir, gateway, k, k) }(candidate)
	}
	w.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	model, err := store.credential(dir)
	if err != nil {
		t.Fatal(err)
	}
	raw := read(t, filepath.Join(home, "config.toml"))
	if !bytes.Contains([]byte(raw), []byte("model = "+quoted(model))) {
		t.Fatal("model/key mismatch after concurrent writes")
	}
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreReportsMissingBackupWhileUsingKeyDock(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	original := "model = 'original'\nmodel_provider = 'openai'\n"
	mustWrite(t, path, original)
	if err := store.apply(home, dir, gateway, "enrolled", "test-key"); err != nil {
		t.Fatal(err)
	}
	managed := read(t, path)
	if err := os.Remove(filepath.Join(dir, stateName)); err != nil {
		t.Fatal(err)
	}
	if !store.configured(home, dir) {
		t.Fatal("the restore action cannot report a missing backup")
	}
	if err := store.restore(home, dir); !errors.Is(err, missingBackup) {
		t.Fatalf("managed config with no backup: got %v", err)
	}
	if read(t, path) != managed {
		t.Fatal("restore without a backup changed the managed config")
	}

	mustWrite(t, path, original)
	if store.configured(home, dir) {
		t.Fatal("restore action enabled for unrelated provider")
	}
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	if read(t, path) != original {
		t.Fatal("restore changed the unrelated config")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restore unexpectedly created config: %v", err)
	}
}

func TestThreeWayRestoreAndReconfigure(t *testing.T) {
	for _, reapply := range []bool{false, true} {
		store, home, dir := testStore(t), t.TempDir(), t.TempDir()
		path := filepath.Join(home, "config.toml")
		original := "model = 'previous' # Original selection\n[features]\nfoo = false\n"
		mustWrite(t, path, original)
		if err := store.apply(home, dir, gateway, "first", "token-a"); err != nil {
			t.Fatal(err)
		}
		changed := strings.Replace(read(t, path), "foo = false", "foo = true # modified by user", 1)
		extra := "\n# trusted by Codex\n[projects.'/new work']\ntrust_level = 'trusted'\n"
		mustWrite(t, path, changed+extra)
		if !store.matches(home, dir, gateway, "first", "token-a") || store.matches(home, dir, gateway, "first", "token-b") {
			t.Fatal("profile status after trust edit")
		}
		if reapply {
			if err := store.apply(home, dir, gateway, "second", "token-b"); err != nil {
				t.Fatal(err)
			}
			if !store.matches(home, dir, gateway, "second", "token-b") || store.matches(home, dir, gateway, "first", "token-a") {
				t.Fatal("stale profile selected")
			}
		}
		if err := store.restore(home, dir); err != nil {
			t.Fatal(err)
		}
		restored := read(t, path)
		for _, want := range []string{"model = 'previous' # Original selection", "foo = true # modified by user", extra} {
			if !strings.Contains(restored, want) {
				t.Fatalf("lost unrelated edit or previous selection, got %q", restored)
			}
		}
		if strings.Contains(restored, providerID) || strings.Contains(restored, "model_provider") {
			t.Fatal("managed settings remain")
		}
	}
}

func TestReapplyKeepsModelChangedInCodex(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	mustWrite(t, path, "model = 'original'\nmodel_provider = 'openai'\n")
	if err := store.apply(home, dir, gateway, "assigned", "first-key"); err != nil {
		t.Fatal(err)
	}
	live := strings.Replace(read(t, path), `model = "assigned"`, `model = "preferred"`, 1)
	const extra = "\n[projects.'new']\ntrust_level = 'trusted'\n"
	mustWrite(t, path, live+extra)
	if model, err := store.matchingModel(home, dir, gateway, "first-key"); model != "preferred" || err != nil {
		t.Fatalf("check did not pick up the live preference: %q, %v", model, err)
	}
	if got := read(t, path); got != live+extra {
		t.Fatal("checking the live model wrote the config")
	}
	for _, update := range []struct{ base, model string }{{gateway, "new-default"}, {gateway + "/", "another-default"}} {
		if err := store.apply(home, dir, update.base, update.model, "next-key"); err != nil {
			t.Fatal(err)
		}
		if !store.matches(home, dir, update.base, "preferred", "next-key") || store.matches(home, dir, update.base, update.model, "next-key") {
			t.Fatal("reapply changed the preferred model")
		}
	}
	const alternate = "https://another.example.test/v1"
	if err := store.apply(home, dir, alternate, "alternate-default", "alternate-key"); err != nil {
		t.Fatal(err)
	}
	if !store.matches(home, dir, alternate, "alternate-default", "alternate-key") {
		t.Fatal("a different gateway did not start with its assigned model")
	}
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	if restored := read(t, path); !strings.Contains(restored, "model = 'original'\nmodel_provider = 'openai'\n") || !strings.Contains(restored, extra) {
		t.Fatal("restore lost original selection or recent project trust")
	}
}

func TestMissingLocalModelFollowsDefault(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	if err := store.apply(home, dir, gateway, "assigned", "sample-key"); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, path, strings.Replace(read(t, path), "model = \"assigned\"\n", "", 1))
	if model, err := store.matchingModel(home, dir, gateway, "sample-key"); model != "" || !errors.Is(err, invalidModel) {
		t.Fatalf("missing model was reported ready: %q, %v", model, err)
	}
	if err := store.apply(home, dir, gateway, "updated-default", "sample-key"); err != nil {
		t.Fatal(err)
	}
	if model, err := store.matchingModel(home, dir, gateway, "sample-key"); model != "updated-default" || err != nil {
		t.Fatalf("model removal did not return to the device default: %q, %v", model, err)
	}
}

func TestSetModelChangesOnlySelectionAndPreservesOriginalConfig(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	const original = "\ufeff# initial config\r\n'model' = 'original' # selection\r\nmodel_provider = 'openai'\r\n"
	mustWrite(t, path, original)
	if err := store.apply(home, dir, gateway, "assigned", "sample-key"); err != nil {
		t.Fatal(err)
	}
	const extra = "\r\n[projects.'new']\r\ntrust_level = 'trusted'\r\n"
	live := strings.Replace(read(t, path), `name = "KeyDock"`, `name = 'KeyDock' # preserve layout`, 1) + extra
	mustWrite(t, path, live)
	if err := store.setModel(home, dir, gateway, "preferred", "sample-key"); err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(live, `'model' = "assigned"`, `'model' = "preferred"`, 1); read(t, path) != want {
		t.Fatal("model selection rewrote unrelated config bytes")
	}
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	if restored := read(t, path); !strings.Contains(restored, original) || !strings.Contains(restored, extra) {
		t.Fatal("restore lost the original config or later project trust")
	}
}

func TestSetModelKeepsExplicitChoiceOfCurrentDefault(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	if err := store.setModel(home, dir, gateway, "assigned", "sample-key"); !errors.Is(err, profileMismatch) {
		t.Fatalf("unenrolled selector returned %v", err)
	}
	if err := store.apply(home, dir, gateway, "assigned", "sample-key"); err != nil {
		t.Fatal(err)
	}
	before := read(t, path)
	if err := store.setModel(home, dir, gateway, "assigned", "sample-key"); err != nil {
		t.Fatal(err)
	}
	if read(t, path) != before {
		t.Fatal("choosing the active model rewrote the config")
	}
	if err := store.apply(home, dir, gateway, "new-default", "rotated-key"); err != nil {
		t.Fatal(err)
	}
	if !store.matches(home, dir, gateway, "assigned", "rotated-key") {
		t.Fatal("reconnecting lost the explicit choice")
	}
}

func TestMatchingModelRejectsProviderAndAuthEdits(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	if err := store.apply(home, dir, gateway, "assigned", "sample-key"); err != nil {
		t.Fatal(err)
	}
	managed := read(t, path)
	if err := store.setModel(home, dir, gateway, "selected", "other-key"); !errors.Is(err, profileMismatch) {
		t.Fatalf("selector accepted the wrong device key: %v", err)
	}
	if err := store.setModel(home, dir, "https://different.example.test/v1", "selected", "sample-key"); !errors.Is(err, profileMismatch) {
		t.Fatalf("selector accepted the wrong gateway: %v", err)
	}
	for i, change := range [][2]string{
		{`model_provider = "keydock-connect"`, `model_provider = "openai"`},
		{gateway, "https://different.example.test/v1"},
		{`args = ["--credential"]`, `args = ["--different"]`},
	} {
		edited := strings.Replace(managed, change[0], change[1], 1)
		mustWrite(t, path, edited)
		if model, err := store.matchingModel(home, dir, gateway, "sample-key"); model != "" || !errors.Is(err, conflict) {
			t.Fatalf("changed provider was reported ready: %q, %v", model, err)
		}
		if got := read(t, path); got != edited {
			t.Fatal("read-only check modified config")
		}
		if i%2 == 0 {
			if err := store.apply(home, dir, gateway, "selected", "sample-key"); err != nil {
				t.Fatalf("apply should back up and repair changed provider: %v", err)
			}
		} else {
			if err := store.setModel(home, dir, gateway, "selected", "sample-key"); err != nil {
				t.Fatalf("setModel should back up and repair changed provider: %v", err)
			}
		}
		if !store.matches(home, dir, gateway, "selected", "sample-key") {
			t.Fatal("repaired config did not match expected model and profile")
		}
		managed = read(t, path)
	}
	if backups := listBackups(t, home); len(backups) != 3 {
		t.Fatalf("expected 3 unique backups, got %d (%v)", len(backups), backups)
	}
}

func TestRestoreAfterCodexRemovesModel(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	mustWrite(t, path, "model = 'original'\r\nmodel_provider = 'openai'\r\n")
	if err := store.apply(home, dir, gateway, "assigned", "sample-key"); err != nil {
		t.Fatal(err)
	}
	live := strings.Replace(read(t, path), "model = \"assigned\"\r\n", "", 1)
	mustWrite(t, path, live)
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	if restored := read(t, path); !strings.HasPrefix(restored, "model = 'original'\r\nmodel_provider = 'openai'\r\n") {
		t.Fatal("restore lost the original model")
	}
}

func TestRelocatedCredentialHelperNeedsResync(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	if err := store.apply(home, dir, gateway, "model", "test-key"); err != nil {
		t.Fatal(err)
	}
	store.executable = func() (string, error) { return filepath.Join(home, "Moved KeyDock Connect"), nil }
	if store.matches(home, dir, gateway, "model", "test-key") || !store.configured(home, dir) {
		t.Fatal("moving the helper should require resync while keeping restore available")
	}
	if err := store.setModel(home, dir, gateway, "selected", "test-key"); !errors.Is(err, profileMismatch) {
		t.Fatalf("selector accepted a different helper: %v", err)
	}
	if err := store.apply(home, dir, gateway, "model", "test-key"); err != nil {
		t.Fatal(err)
	}
	if !store.matches(home, dir, gateway, "model", "test-key") {
		t.Fatal("resync did not update the credential helper path")
	}
}

func TestKeepNewTrustAfterFirstInstall(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	if err := store.apply(home, dir, gateway, "foo", "sample"); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, path, read(t, path)+"\n[projects.'new']\ntrust_level = 'trusted'\n")
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	doc, err := parseSettings([]byte(read(t, path)))
	if err != nil || len(doc) != 1 || doc["projects"] == nil {
		t.Fatal("new user settings did not survive restoration")
	}
}

func TestKeepEditedInlineOtherProvider(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	original := "model_providers = { other = { name = 'legacy' } }\n"
	mustWrite(t, path, original)
	if err := store.apply(home, dir, gateway, "foo", "sample"); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, path, strings.Replace(read(t, path), "legacy", "changed", 1))
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(t, path), "other = { name = 'changed' }") || strings.Contains(read(t, path), providerID) {
		t.Fatal("foreign inline provider lost")
	}
}

func TestFirstApplyRebasesEditDuringPrepare(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	const latest = "# a different editor saved this before our commit\n"
	protect := store.seal
	edited := false
	store.seal = func(data []byte) ([]byte, error) {
		if !edited {
			edited = true
			mustWrite(t, path, latest)
		}
		return protect(data)
	}
	if err := store.apply(home, dir, gateway, "first", "key"); err != nil {
		t.Fatal(err)
	}
	if backups := listBackups(t, home); len(backups) != 1 || read(t, backups[0]) != latest {
		t.Fatal("concurrent edit was not backed up byte for byte")
	}
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); got != latest {
		t.Fatal("restoring the original config lost the concurrent edit")
	}
}

func TestApplyKeepsModelEditDuringPrepare(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	if err := store.apply(home, dir, gateway, "assigned", "old-key"); err != nil {
		t.Fatal(err)
	}
	newer := strings.Replace(read(t, path), `model = "assigned"`, `model = "newer"`, 1)
	protect := store.seal
	edited := false
	store.seal = func(data []byte) ([]byte, error) {
		if !edited {
			edited = true
			mustWrite(t, path, newer)
		}
		return protect(data)
	}
	if err := store.apply(home, dir, gateway, "replacement", "next-key"); err != nil {
		t.Fatal(err)
	}
	if !store.matches(home, dir, gateway, "newer", "next-key") {
		t.Fatal("reconnect lost the newer model selection or failed to rotate the credentials")
	}
}

func TestSetModelOverwritesRepeatedEditsWithBackup(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	if err := store.apply(home, dir, gateway, "assigned", "device-key"); err != nil {
		t.Fatal(err)
	}
	protect := store.seal
	var latest string
	store.seal = func(data []byte) ([]byte, error) {
		var s state
		if err := json.Unmarshal(data, &s); err != nil {
			t.Fatal(err)
		}
		if s.Pending != nil {
			latest = read(t, path) + "# another editor saved during preparation\n"
			mustWrite(t, path, latest)
		}
		return protect(data)
	}
	if err := store.setModel(home, dir, gateway, "selected", "device-key"); err != nil {
		t.Fatal(err)
	}
	if !store.matches(home, dir, gateway, "selected", "device-key") {
		t.Fatal("the requested model was not applied")
	}
	backups := listBackups(t, home)
	if len(backups) != 1 || read(t, backups[0]) != latest {
		t.Fatal("the last overwritten configuration was not backed up")
	}
	mustWrite(t, path, read(t, backups[0]))
	if !store.matches(home, dir, gateway, "assigned", "device-key") {
		t.Fatal("restoring the backup did not recover the previous model")
	}
}

func TestApplyBacksUpEditsMadeDuringBackup(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	if err := store.apply(home, dir, gateway, "assigned", "key"); err != nil {
		t.Fatal(err)
	}
	now := store.now
	var latest string
	var edits int
	store.now = func() time.Time {
		if edits < 2 {
			edits++
			latest = read(t, path) + "# external edit during backup\n"
			mustWrite(t, path, latest)
		}
		return now()
	}
	if err := store.setModel(home, dir, gateway, "selected", "key"); err != nil {
		t.Fatal(err)
	}
	backups := listBackups(t, home)
	if edits != 2 || len(backups) == 0 || read(t, backups[len(backups)-1]) != latest {
		t.Fatal("history lost the latest edit made during a backup")
	}
	if !store.matches(home, dir, gateway, "selected", "key") {
		t.Fatal("the selected model was not saved")
	}
}

func TestApplyLeavesConfigAndCredentialIntactWhenBackupFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("this test uses Unix directory permissions")
	}
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	if err := store.apply(home, dir, gateway, "assigned", "old-key"); err != nil {
		t.Fatal(err)
	}
	before := read(t, path)
	if err := os.Chmod(home, 0500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(home, 0700)
	if probe, err := os.CreateTemp(home, "permission-probe-"); err == nil {
		probe.Close()
		t.Skip("test account can create files in a read-only directory")
	} else if !errors.Is(err, fs.ErrPermission) {
		t.Fatal(err)
	}
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	now := store.now
	store.now = func() time.Time {
		if err := os.Chmod(home, 0500); err != nil {
			t.Fatal(err)
		}
		return now()
	}
	err := store.apply(home, dir, gateway, "new-model", "new-key")
	if !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), "无法备份现有 Codex 配置") {
		t.Fatalf("expected a backup error: %v", err)
	}
	if got := read(t, path); got != before {
		t.Fatal("the live config changed while its backup was unavailable")
	}
	if !store.matches(home, dir, gateway, "assigned", "old-key") {
		t.Fatal("a failed backup changed the protected profile")
	}
	// Updating only the credential leaves the TOML unchanged and needs no
	// writable config directory or extra copy of the same contents.
	if err := store.apply(home, dir, gateway, "assigned", "rotated-key"); err != nil {
		t.Fatal(err)
	}
	if !store.matches(home, dir, gateway, "assigned", "rotated-key") || len(listBackups(t, home)) != 0 {
		t.Fatal("credential-only update changed the file or created a backup")
	}
}

// Starting the helper through a symlink must not change the recorded command.
func TestCanonicalPathResolvesSymlinkedLaunchers(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "KeyDock Connect")
	if err := os.WriteFile(real, nil, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "keydock-connect")
	if err := os.Symlink(real, link); err != nil {
		t.Skipf("symbolic links are unavailable on this account: %v", err)
	}
	// macOS t.TempDir reports /var/... while EvalSymlinks resolves /var ->
	// /private/var, so the expectation needs the same canonicalization.
	resolved, err := filepath.EvalSymlinks(real)
	if err != nil {
		t.Fatal(err)
	}
	if got := canonicalPath(link); got != resolved {
		t.Fatalf("canonicalPath(%q) = %q, want %q", link, got, resolved)
	}
	missing := filepath.Join(dir, "missing")
	if got := canonicalPath(missing); got != missing {
		t.Fatalf("an unresolvable path was rewritten to %q", got)
	}
}

// One locked pass reports the live model and the provider selection together.
func TestStateReadsModelAndSelectionInOnePass(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	mustWrite(t, path, "model = 'old-model'\n\"model_provider\" = 'elsewhere'\n")
	if _, _, err := store.state(home, dir, gateway, "key"); !errors.Is(err, profileMismatch) {
		t.Fatalf("a fresh install reported %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, stateName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a status read created state files: %v", err)
	}
	if err := store.apply(home, dir, gateway, "model-a", "token-a"); err != nil {
		t.Fatal(err)
	}
	model, configured, err := store.state(home, dir, gateway, "token-a")
	if err != nil || model != "model-a" || !configured {
		t.Fatalf("configured state: model %q, configured %v, error %v", model, configured, err)
	}
	// A foreign profile mismatches while the KeyDock provider stays selected.
	if model, configured, err = store.state(home, dir, gateway, "token-b"); !errors.Is(err, profileMismatch) || model != "" || !configured {
		t.Fatalf("mismatched profile: model %q, configured %v, error %v", model, configured, err)
	}
	// Removing the model value fails the lookup but keeps the provider selection.
	broken := strings.Replace(read(t, path), `model = "model-a"`, `model = ""`, 1)
	mustWrite(t, path, broken)
	if model, configured, err = store.state(home, dir, gateway, "token-a"); !errors.Is(err, invalidModel) || model != "" || !configured {
		t.Fatalf("invalid model value: model %q, configured %v, error %v", model, configured, err)
	}
	// An unrelated provider deselects KeyDock entirely.
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	if _, configured, _ = store.state(home, dir, gateway, "token-a"); configured {
		t.Fatal("a restored configuration still reported the KeyDock provider")
	}
}

func TestRecoverPreservesExternalProviderForRestore(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	if err := store.apply(home, dir, gateway, "assigned", "key-1"); err != nil {
		t.Fatal(err)
	}
	switched := strings.Replace(read(t, path), `model_provider = "keydock-connect"`, `model_provider = "openai"`, 1)
	switched = strings.Replace(switched, `model = "assigned"`, `model = "o3"`, 1) + "\n[projects.'/team']\ntrust_level = 'trusted'\n"
	mustWrite(t, path, switched)

	if err := store.apply(home, dir, gateway, "new-default", "key-2"); err != nil {
		t.Fatal(err)
	}
	backups := listBackups(t, home)
	if len(backups) != 1 || read(t, backups[0]) != switched {
		t.Fatalf("expected backup of switched config, got %v", backups)
	}
	if !store.matches(home, dir, gateway, "new-default", "key-2") {
		t.Fatal("repaired config does not match new profile")
	}
	if err := store.restore(home, dir); err != nil {
		t.Fatal(err)
	}
	restored := read(t, path)
	for _, want := range []string{`model_provider = "openai"`, `model = "o3"`, `[projects.'/team']`} {
		if !strings.Contains(restored, want) {
			t.Fatalf("restore lost %q in %q", want, restored)
		}
	}
	if strings.Contains(restored, providerID) {
		t.Fatalf("restore left keydock provider behind: %q", restored)
	}
}

func TestRecoverCorruptedAndDeletedAndInvalidTypeConfigs(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")

	// Corrupted TOML on first connect.
	const broken = "model = [unclosed\n"
	mustWrite(t, path, broken)
	if err := store.apply(home, dir, gateway, "model-a", "key-a"); err != nil {
		t.Fatalf("corrupted TOML recovery failed: %v", err)
	}
	if !store.matches(home, dir, gateway, "model-a", "key-a") {
		t.Fatal("repaired config from corrupted TOML does not match")
	}
	backups := listBackups(t, home)
	if len(backups) != 1 || read(t, backups[0]) != broken {
		t.Fatalf("expected backup of broken TOML, got %v", backups)
	}

	// Deleted config.toml while active.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := store.apply(home, dir, gateway, "model-b", "key-b"); err != nil {
		t.Fatalf("deleted config recovery failed: %v", err)
	}
	if !store.matches(home, dir, gateway, "model-b", "key-b") {
		t.Fatal("recreated config does not match")
	}
	if len(listBackups(t, home)) != 1 {
		t.Fatal("deleted config should not create an extra backup file")
	}

	// Invalid field types in valid TOML.
	const badTypes = "model = 123\nmodel_providers = \"bad\"\nmcp_servers = \"bad\"\ndeveloper_instructions = 42\n[features]\nkeep = true\n"
	mustWrite(t, path, badTypes)
	if err := store.apply(home, dir, gateway, "model-c", "key-c"); err != nil {
		t.Fatalf("invalid types recovery failed: %v", err)
	}
	if !store.matches(home, dir, gateway, "model-c", "key-c") {
		t.Fatal("repaired config from invalid types does not match")
	}
	if !strings.Contains(read(t, path), "keep = true") {
		t.Fatal("repaired config from invalid types lost unrelated settings")
	}
	if len(listBackups(t, home)) != 2 {
		t.Fatal("expected second backup for invalid types config")
	}
}

func TestRecoverAfterInterruptedPendingAndExternalEdit(t *testing.T) {
	store, home, dir := testStore(t), t.TempDir(), t.TempDir()
	path := filepath.Join(home, "config.toml")
	originalSeal := store.seal
	count := 0
	store.seal = func(data []byte) ([]byte, error) {
		count++
		if count == 2 {
			return nil, errors.New("synthetic crash after write")
		}
		return originalSeal(data)
	}
	if err := store.apply(home, dir, gateway, "model-a", "key-a"); err == nil {
		t.Fatal("expected synthetic crash")
	}
	store.seal = originalSeal
	const external = "model = 'custom'\nmodel_provider = 'other'\n"
	mustWrite(t, path, external)

	if _, err := store.matchingModel(home, dir, gateway, "key-a"); !errors.Is(err, conflict) {
		t.Fatalf("expected conflict on read-only check after pending+external edit, got %v", err)
	}
	if err := store.apply(home, dir, gateway, "model-b", "key-b"); err != nil {
		t.Fatalf("apply should recover from pending+external edit: %v", err)
	}
	if !store.matches(home, dir, gateway, "model-b", "key-b") {
		t.Fatal("recovered config does not match")
	}
	backups := listBackups(t, home)
	if len(backups) != 1 || read(t, backups[0]) != external {
		t.Fatalf("expected backup of external edit after pending crash, got %v", backups)
	}
}
