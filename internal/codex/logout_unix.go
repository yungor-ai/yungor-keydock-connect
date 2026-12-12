//go:build !windows

package codex

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func codexCLI() string {
	if os.Geteuid() == 0 {
		return ""
	}
	if runtime.GOOS == "darwin" {
		// Apps opened from Finder generally do not inherit a shell PATH.
		dirs := []string{"/Applications"}
		home, _ := os.UserHomeDir()
		if filepath.IsAbs(home) {
			dirs = append(dirs, filepath.Join(home, "Applications"))
		}
		for _, dir := range dirs {
			for _, app := range []string{"Codex.app", "ChatGPT.app"} {
				resources := filepath.Join(dir, app, "Contents", "Resources")
				for _, path := range []string{"codex-cli/CodexCLI.app/Contents/MacOS/codex", "codex"} {
					if bin, err := exec.LookPath(filepath.Join(resources, path)); err == nil {
						return bin
					}
				}
			}
		}
		if filepath.IsAbs(home) {
			if bin, err := exec.LookPath(filepath.Join(home, ".local", "bin", "codex")); err == nil {
				return bin
			}
		}
	}
	if bin, err := exec.LookPath("codex"); err == nil && filepath.IsAbs(bin) {
		return bin
	}
	return ""
}

func configureLogout(*exec.Cmd) {}
