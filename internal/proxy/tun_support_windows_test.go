package proxy

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsTUNManualProxyConflictDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		flags uint32
		want  string
	}{
		{1 | 8, ""}, // DIRECT and AUTO_DETECT alone do not block TUN.
		{1 | 2, "tun_preflight_manual_proxy"},
		{1 | 4, "tun_preflight_proxy_script"},
		{1 | 2 | 4 | 8, "tun_preflight_manual_and_script"},
	} {
		err := checkWindowsProxyConflict(tc.flags)
		if tc.want == "" {
			if err != nil {
				t.Errorf("flags %d unexpectedly blocked TUN: %v", tc.flags, err)
			}
			continue
		}
		var failure interface{ DiagnosticClass() string }
		if !errors.As(err, &failure) || failure.DiagnosticClass() != tc.want {
			t.Errorf("proxy preflight for flags %d = %v, want class %s", tc.flags, err, tc.want)
		}
	}
}

func TestWindowsTUNSupportPathStatuses(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, windowsTUNCoreExe)
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path      string
		directory bool
		want      string
	}{
		{root, true, "存在"},
		{file, false, "存在"},
		{file, true, "类型不符"},
		{filepath.Join(root, "missing.exe"), false, "缺失"},
		{`\\private-host\private-share\mihomo.exe`, false, "路径非固定本机磁盘，跳过检查"},
	} {
		if got := windowsTUNPathStatus(tc.path, tc.directory, nil); got != tc.want {
			t.Errorf("path status for %s = %q, want %q", tc.path, got, tc.want)
		}
	}
	err := &os.PathError{Op: "stat", Path: `C:\private-account\private-app`, Err: windows.ERROR_ACCESS_DENIED}
	if got := windowsTUNUnavailable(err); got != "无法检查，系统错误码 5" {
		t.Fatalf("native error leaked path or lost code: %q", got)
	}
}

func TestWindowsTUNSupportRedactsLaunchLocation(t *testing.T) {
	root := t.TempDir()
	install := filepath.Join(root, windowsTUNInstallDir)
	if got := windowsTUNRunningProgram(filepath.Join(install, windowsTUNExecutable), install); got != `%ProgramFiles%\KeyDock Connect\KeyDockConnect.exe` {
		t.Fatalf("standard install received unexpected path label %q", got)
	}
	for _, path := range []string{
		filepath.Join(root, "private-account", "private-app.exe"),
		`\\private-host\private-share\private-app.exe`,
	} {
		got := windowsTUNRunningProgram(path, install)
		if !strings.HasSuffix(got, `\[文件名已隐藏]`) || strings.Contains(got, "private-") {
			t.Fatalf("report leaked launch path or filename: %q", got)
		}
	}
	manager := New("", `\\private-host\private-share\core\mihomo.exe`)
	lines := strings.Join(manager.WindowsTUNSupport(), "\n")
	if strings.Contains(lines, "private-") ||
		!strings.Contains(lines, `当前核心文件：<当前程序目录>\core\mihomo.exe（路径非固定本机磁盘，跳过检查）`) ||
		!strings.Contains(lines, "当前进程管理员权限：") {
		t.Fatal("report leaked core path or lost an independent support check")
	}
}

func TestWindowsTUNSupportDoesNotFollowReparsePoints(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(root, "linked")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
			t.Skip("Windows token does not allow symbolic links")
		}
		t.Fatal(err)
	}
	if got := windowsTUNPathStatus(filepath.Join(link, windowsTUNCoreExe), false, nil); got != "路径包含重解析点，跳过检查" {
		t.Fatalf("path probe followed a link: %q", got)
	}
}
