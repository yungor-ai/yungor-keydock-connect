package imagemcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
)

func TestSetupWorkspaceSeparatesImageFilesAndCredentials(t *testing.T) {
	parent := t.TempDir()
	state := filepath.Join(parent, "application-state")
	if err := os.MkdirAll(filepath.Join(state, "subdirectory"), 0700); err != nil {
		t.Fatal(err)
	}
	defaultPath := filepath.Join(parent, "images")
	configured, err := SetupWorkspace(defaultPath, "", state)
	if err != nil {
		t.Fatalf("create private image directory: %v", err)
	}
	if info, err := os.Stat(configured); err != nil || !info.IsDir() {
		t.Fatalf("default image directory is missing: %v", err)
	}
	for _, unsafe := range []string{parent, state, filepath.Join(state, "subdirectory"), "relative/path"} {
		if _, err := SetupWorkspace(defaultPath, unsafe, state); err == nil {
			t.Errorf("unsafe override %q accepted", unsafe)
		}
	}
	if _, err := SetupWorkspace(defaultPath, filepath.Join(parent, "nonexistent"), state); err == nil {
		t.Error("the explicit directory was created instead of being rejected")
	}
	if _, err := SetupWorkspace(defaultPath, configured, state); err != nil {
		t.Fatalf("accept existing independent directory: %v", err)
	}
	aliasedCase := filepath.Join(parent, "APPLICATION-STATE")
	if _, err := os.Stat(aliasedCase); err == nil {
		if _, err := SetupWorkspace(defaultPath, aliasedCase, state); err == nil {
			t.Error("a differently-cased path to the credential directory was accepted")
		}
		if _, err := SetupWorkspace(defaultPath, state, filepath.Join(aliasedCase, "subdirectory")); err == nil {
			t.Error("an ancestor of the differently-cased credential path was accepted")
		}
	}
}

func TestImageFilesStayInAuthorizedWorkspace(t *testing.T) {
	workspace, outside := t.TempDir(), t.TempDir()
	ctx := WithWorkspace(context.Background(), workspace)
	var requests atomic.Int32
	gw := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		fmt.Fprintf(w, `{"data":[{"b64_json":%q}]}`, base64.StdEncoding.EncodeToString(tinyPNG))
	}))
	defer gw.Close()
	server := Server{HTTP: gw.Client()}
	const key = "test-workspace-key"
	generate := func(ctx context.Context, output string) error {
		_, err := server.generateImage(ctx, gw.URL, key, generateArgs{Prompt: "mountain pass", OutputPath: output})
		return err
	}
	if err := generate(context.Background(), filepath.Join(workspace, "without-root.png")); err == nil {
		t.Error("an image request without an authorized workspace was accepted")
	}
	if err := generate(ctx, filepath.Join(outside, "external.png")); err == nil {
		t.Error("an absolute output outside the workspace was accepted")
	}
	if err := generate(ctx, filepath.Join("..", "traversal-output.png")); err == nil {
		t.Error("a relative output outside the workspace was accepted")
	}
	if err := generate(ctx, "not-an-image.txt"); err == nil {
		t.Error("a non-image extension was accepted")
	}
	_, err := server.generateImage(ctx, gw.URL, key, generateArgs{
		Prompt: "mountain pass", OutputPath: "conflict.png", commonOptions: commonOptions{OutputFormat: "jpeg"},
	})
	if err == nil {
		t.Error("an output extension that conflicts with the explicit format was accepted")
	}
	outsideInput := filepath.Join(outside, "source.png")
	if err := os.WriteFile(outsideInput, tinyPNG, 0600); err != nil {
		t.Fatal(err)
	}
	_, err = server.editImage(ctx, gw.URL, key, editArgs{
		ImagePaths: []string{outsideInput}, Prompt: "change the sky", OutputPath: "edited.png",
	})
	if err == nil {
		t.Error("an input image outside the workspace was accepted")
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("invalid paths made %d gateway requests", got)
	}

	output := filepath.Join(workspace, "results", "new.png")
	if err := generate(ctx, filepath.Join("results", "new.png")); err != nil {
		t.Fatalf("valid relative output path: %v", err)
	}
	if got, err := os.ReadFile(output); err != nil || !bytes.Equal(got, tinyPNG) {
		t.Fatalf("output was not saved under the authorized workspace: %v", err)
	}
	if err := generate(ctx, filepath.Join(workspace, "absolute.png")); err != nil {
		t.Fatalf("valid absolute output inside the workspace: %v", err)
	}
	if err := generate(ctx, "filename-without-extension"); err != nil {
		t.Fatalf("extensionless output should still default to PNG: %v", err)
	}
	if err := generate(ctx, output); err == nil {
		t.Error("an existing image was accepted as an output")
	}
	if got := requests.Load(); got != 3 {
		t.Fatalf("an attempted overwrite reached the gateway: %d requests", got)
	}
}

func TestImageOutputCannotOverwriteFileCreatedDuringRequest(t *testing.T) {
	workspace := t.TempDir()
	ctx := WithWorkspace(context.Background(), workspace)
	output := filepath.Join(workspace, "result.png")
	original := []byte("created while the gateway was responding")
	gw := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := os.WriteFile(output, original, 0600); err != nil {
			t.Errorf("create competing destination: %v", err)
		}
		fmt.Fprintf(w, `{"data":[{"b64_json":%q}]}`, base64.StdEncoding.EncodeToString(tinyPNG))
	}))
	defer gw.Close()
	server := Server{HTTP: gw.Client()}
	_, err := server.generateImage(ctx, gw.URL, "test-workspace-key", generateArgs{Prompt: "red circle", OutputPath: output})
	if err == nil {
		t.Error("gateway result overwrote an existing file")
	}
	if found, readErr := os.ReadFile(output); readErr != nil || !bytes.Equal(found, original) {
		t.Fatalf("destination did not retain concurrent writes: %v", readErr)
	}
}

func TestImageFilesRejectLinksLeavingWorkspace(t *testing.T) {
	workspace, outside := t.TempDir(), t.TempDir()
	link := filepath.Join(workspace, "linked")
	if err := os.Symlink(outside, link); err != nil {
		if runtime.GOOS != "windows" {
			t.Skipf("creating a directory link needs a platform privilege: %v", err)
		}
		// Junctions exercise the Windows reparse-point boundary without requiring
		// the elevated privilege needed to create a directory symlink.
		powershell := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
		command := exec.Command(powershell, "-NoProfile", "-NonInteractive", "-Command",
			`$ErrorActionPreference = 'Stop'; New-Item -ItemType Junction -Path $env:KEYDOCK_TEST_JUNCTION -Value $env:KEYDOCK_TEST_JUNCTION_TARGET | Out-Null`)
		command.Env = append(os.Environ(), "KEYDOCK_TEST_JUNCTION="+link, "KEYDOCK_TEST_JUNCTION_TARGET="+outside)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("could not create the Windows directory junction: %v\n%s", err, output)
		}
		t.Log("exercising Windows reparse-point containment using a directory junction")
	}
	t.Cleanup(func() {
		if err := os.Remove(link); err != nil && !os.IsNotExist(err) {
			t.Errorf("remove directory link: %v", err)
		}
	})
	if err := os.WriteFile(filepath.Join(outside, "private.png"), tinyPNG, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(link, "private.png")); err != nil || !bytes.Equal(got, tinyPNG) {
		t.Fatalf("directory link fixture does not lead outside the workspace: %v", err)
	}
	ctx := WithWorkspace(context.Background(), workspace)
	var requests atomic.Int32
	gw := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		fmt.Fprintf(w, `{"data":[{"b64_json":%q}]}`, base64.StdEncoding.EncodeToString(tinyPNG))
	}))
	defer gw.Close()
	server := Server{HTTP: gw.Client()}
	_, err := server.generateImage(ctx, gw.URL, "test-workspace-key", generateArgs{
		Prompt: "red circle", OutputPath: filepath.Join("linked", "result.png"),
	})
	if err == nil {
		t.Error("an output through a directory link outside the workspace was accepted")
	}
	_, err = server.editImage(ctx, gw.URL, "test-workspace-key", editArgs{
		ImagePaths: []string{filepath.Join("linked", "private.png")}, Prompt: "change the sky", OutputPath: "edited.png",
	})
	if err == nil {
		t.Error("an input through a directory link outside the workspace was accepted")
	}
	if got := requests.Load(); got != 0 {
		t.Fatalf("escaped directory links made %d gateway requests", got)
	}
}
