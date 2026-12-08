package atomicfile

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWriteReplacesAtomicallyWithPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "state.bin")
	if err := Write(path, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "first" {
		t.Fatalf("read back %q, %v", data, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("permissions: %v, %v", info.Mode().Perm(), err)
	}
	// A replacement keeps the same name for other readers of the path.
	if err := Write(path, []byte("second"), 0640); err != nil {
		t.Fatal(err)
	}
	if data, err = os.ReadFile(path); err != nil || string(data) != "second" {
		t.Fatalf("replacement read back %q, %v", data, err)
	}
	if info, err = os.Stat(path); err != nil || info.Mode().Perm() != 0640 {
		t.Fatalf("replacement permissions: %v, %v", info.Mode().Perm(), err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 || entries[0].Name() != "state.bin" {
		t.Fatalf("temporary files remained: %v, %v", entries, err)
	}
}

func TestWriteOverwritesExistingForeignFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "history.json")
	if err := os.WriteFile(path, []byte("previous"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := Write(path, []byte("next"), 0600); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "next" {
		t.Fatalf("read back %q, %v", data, err)
	}
	entries, _ := os.ReadDir(dir)
	if !slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.Name() == "history.json" }) || len(entries) != 1 {
		t.Fatalf("unexpected directory entries: %v", entries)
	}
}
