package codex

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

func codexCLI() string {
	// TUN mode can run elevated. Never launch a user-installed executable
	// under that token, or start a cmd.exe / PowerShell shim.
	if windows.GetCurrentProcessToken().IsElevated() {
		return ""
	}
	if local, err := os.UserCacheDir(); err == nil && filepath.IsAbs(local) {
		for _, prefix := range []string{"Programs", ""} {
			if bin, err := exec.LookPath(filepath.Join(local, prefix, "OpenAI", "Codex", "bin", "codex.exe")); err == nil {
				return bin
			}
		}
	}
	if bin, err := exec.LookPath("codex.exe"); err == nil && filepath.IsAbs(bin) {
		return bin
	}
	return ""
}

func configureLogout(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
