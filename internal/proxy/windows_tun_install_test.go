package proxy

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsTUNInstallPreflight(t *testing.T) {
	root := t.TempDir()
	programFiles := filepath.Join(root, "Program Files")
	installDir := filepath.Join(programFiles, "KeyDock Connect")
	exe := filepath.Join(installDir, "KeyDockConnect.exe")
	core := filepath.Join(installDir, "core", "mihomo.exe")
	portableExe := filepath.Join(root, "portable", "KeyDockConnect.exe")
	portableCore := filepath.Join(root, "portable", "core", "mihomo.exe")
	for _, path := range []string{exe, core, portableExe, portableCore} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		name, programFiles, executable, core, wantClass string
	}{
		{"installed", programFiles, exe, core, ""},
		{"different install location", programFiles, portableExe, portableCore, "tun_preflight_executable_location"},
		{"different install location before core check", programFiles, portableExe, filepath.Join(root, "missing.exe"), "tun_preflight_executable_location"},
		{"Program Files unavailable", filepath.Join(root, "unavailable"), exe, core, "tun_preflight_program_files"},
		{"cannot resolve executable", programFiles, filepath.Join(installDir, "missing.exe"), core, "tun_preflight_executable_path"},
		{"core missing", programFiles, exe, filepath.Join(installDir, "missing", "mihomo.exe"), "tun_preflight_core_missing"},
		{"core outside the install", programFiles, exe, portableCore, "tun_preflight_core_location"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkTUNInstallPaths(tc.programFiles, tc.executable, tc.core)
			if tc.wantClass == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var failure interface{ DiagnosticClass() string }
			if !errors.As(err, &failure) || failure.DiagnosticClass() != tc.wantClass {
				t.Fatalf("preflight error = %v, want class %s", err, tc.wantClass)
			}
			if tc.wantClass == "tun_preflight_core_missing" && !errors.Is(err, os.ErrNotExist) {
				t.Fatal("core preflight failure lost the OS error")
			}
		})
	}
}
