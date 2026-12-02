package imagegen

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestArguments(t *testing.T) {
	for _, args := range [][]string{
		{"generate", "--prompt=--red", "--out", "pictures/red circle.png"},
		{"edit", "--image", "in.png", "--image", "two.png", "--mask", "mask.png", "--dry-run"},
		{"generate-batch", "--input", "jobs.jsonl", "--out-dir", "images", "--concurrency", "2"},
	} {
		if err := validateArguments(args); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		nil, {"-c", "1"}, {"run", "other.py"}, {"generate", "--base-url=https://other.invalid"},
		{"generate", "--prompt", "--api-key"}, {"generate", "--api-key", "x"}, {"generate", "--dry-run=yes"},
	} {
		if err := validateArguments(args); err == nil {
			t.Errorf("unexpectedly accepted %q", args)
		}
	}
}

func TestRedactAcrossWrites(t *testing.T) {
	for _, split := range []int{1, 2, 5, 13, 100} {
		var out bytes.Buffer
		w := redactedWriter{dst: &out, secret: []byte("secret")}
		data := []byte("sec!secretsecret s secret/end secr")
		for len(data) > 0 {
			n := min(split, len(data))
			if _, err := w.Write(data[:n]); err != nil {
				t.Fatal(err)
			}
			data = data[n:]
		}
		if err := w.flush(); err != nil {
			t.Fatal(err)
		}
		if want := "sec![redacted][redacted] s [redacted]/end secr"; out.String() != want {
			t.Errorf("split=%d: %q, want %q", split, out.String(), want)
		}
	}
}

func TestConcurrentProjectPreparation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "imagegen")
	var workers sync.WaitGroup
	for range 12 {
		workers.Go(func() {
			project, err := prepareProject(dir)
			if err != nil {
				t.Error(err)
				return
			}
			for name, want := range map[string][]byte{"uv.lock": lockFile, "pyproject.toml": projectFile} {
				got, err := os.ReadFile(filepath.Join(project, name))
				if err != nil || !bytes.Equal(got, want) {
					t.Errorf("incomplete manifest %s: %v", name, err)
				}
			}
		})
	}
	workers.Wait()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected one published project, got %d: %v", len(entries), err)
	}
	if err := os.WriteFile(filepath.Join(dir, entries[0].Name(), "uv.lock"), []byte("different lock"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := prepareProject(dir); err == nil {
		t.Fatal("expected to reject changed lockfile before installing dependencies")
	}
}

const fixtureKey = "imagegen-test-credential"
const fixtureBase = "https://images.example.test/v1"

func TestMain(m *testing.M) {
	name := strings.ToLower(strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe"))
	if name == "uv" || name == "python" {
		if err := fixtureProcess(name, os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

// The test binary stands in for the packaged uv and the installed Python on
// both platforms. It checks what each child can observe, without networking.
func fixtureProcess(name string, args []string) error {
	for _, env := range []string{"OPENAI_LOG", "PYTHONPATH", "UV_INDEX_URL", "HTTP_PROXY", "SSLKEYLOGFILE"} {
		if os.Getenv(env) != "" {
			return fmt.Errorf("inherited %s", env)
		}
	}
	if name == "uv" {
		if os.Getenv("OPENAI_API_KEY") != "" || os.Getenv("OPENAI_BASE_URL") != "" {
			return errors.New("installer received credentials")
		}
		project, err := os.Getwd()
		if err != nil {
			return err
		}
		want := []string{"sync", "--project", project, "--frozen", "--no-build", "--no-dev", "--no-install-project", "--managed-python", "--python", "3.12", "--no-config"}
		// Darwin resolves temporary path symlinks; Windows ignores path case.
		if len(args) > 2 {
			want[2] = args[2]
			actual, actualErr := os.Stat(project)
			requested, requestedErr := os.Stat(args[2])
			if actualErr != nil || requestedErr != nil || !os.SameFile(actual, requested) {
				return errors.New("unexpected installation working directory")
			}
		}
		if !slices.Equal(args, want) {
			return errors.New("unexpected dependency sync arguments")
		}
		if err := os.Remove(filepath.Join(os.Getenv("HOME"), "fail-once")); err == nil {
			return errors.New("synthetic interrupted sync")
		}
		self, err := os.Executable()
		if err != nil {
			return err
		}
		python := filepath.Join(os.Getenv("UV_PROJECT_ENVIRONMENT"), "bin", "python")
		if runtime.GOOS == "windows" {
			python = filepath.Join(os.Getenv("UV_PROJECT_ENVIRONMENT"), "Scripts", "python.exe")
		}
		return installFixture(self, python)
	}
	if os.Getenv("OPENAI_BASE_URL") != fixtureBase || os.Getenv("OPENAI_API_KEY") != fixtureKey {
		return errors.New("model credential or destination was not restricted to the active profile")
	}
	if len(args) != 5 || args[0] != "-I" || !strings.HasSuffix(args[1], filepath.Join(".system", "imagegen", "scripts", "image_gen.py")) ||
		!slices.Equal(args[2:], []string{"generate", "--prompt", "red square"}) {
		return errors.New("unexpected imagegen command")
	}
	fmt.Fprintln(os.Stdout, "image complete")
	fmt.Fprintln(os.Stderr, "an upstream error could echo "+fixtureKey)
	return os.WriteFile("fixture-result", []byte("done"), 0600)
}

func installFixture(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	// Windows can prevent removing a hard link to the running test binary.
	// Each fixture needs its own file so TempDir can remove it after it exits.
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

func TestRunIsolatesCredentialAndRetriesSync(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	home := filepath.Join(root, "codex")
	state := filepath.Join(root, "state")
	script := filepath.Join(home, "skills", ".system", "imagegen", "scripts", "image_gen.py")
	if err := os.MkdirAll(filepath.Dir(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, nil, 0600); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(root, "Connect.app", "Contents", "MacOS", "KeyDock Connect")
	uv := filepath.Join(root, "Connect.app", "Contents", "Helpers", "uv")
	if runtime.GOOS == "windows" {
		executable, uv = filepath.Join(root, "Connect.exe"), filepath.Join(root, "runtime", "uv.exe")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := installFixture(self, uv); err != nil {
		t.Fatal(err)
	}
	for _, env := range []string{"OPENAI_BASE_URL", "OPENAI_API_KEY", "OPENAI_LOG", "PYTHONPATH", "UV_INDEX_URL", "HTTP_PROXY", "SSLKEYLOGFILE"} {
		t.Setenv(env, "inherited-value")
	}
	diagnostic, err := os.CreateTemp(root, "stderr")
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = diagnostic
	defer func() { os.Stderr = old; diagnostic.Close() }()
	dir := filepath.Join(state, "imagegen")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fail-once"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	run := func() error {
		return Run(context.Background(), home, state, executable, fixtureBase, fixtureKey, []string{"generate", "--prompt", "red square"})
	}
	if err := run(); err == nil {
		t.Fatal("expected first environment preparation to fail")
	}
	if _, err := os.Stat("fixture-result"); !os.IsNotExist(err) {
		t.Fatal("inference ran after a failed install")
	}
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("fixture-result"); err != nil {
		t.Error("image command did not preserve caller working directory", err)
	}
	data, err := os.ReadFile(diagnostic.Name())
	if err != nil || bytes.Contains(data, []byte(fixtureKey)) || !bytes.Contains(data, []byte("[redacted]")) {
		t.Error("subprocess diagnostics did not redact its credential")
	}
}
