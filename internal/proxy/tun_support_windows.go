package proxy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// WindowsTUNSupport captures local observations and only emits fixed path labels.
func (m *Manager) WindowsTUNSupport() []string {
	programFiles, programFilesErr := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, windows.KF_FLAG_DONT_VERIFY)
	installDir := filepath.Join(programFiles, windowsTUNInstallDir)
	exe, exeErr := os.Executable()
	running := windowsTUNUnavailable(exeErr)
	if exeErr == nil {
		running = windowsTUNRunningProgram(exe, installDir)
	}
	elevated, elevationErr := windowsTUNProcessElevation()
	elevation := windowsTUNUnavailable(elevationErr)
	if elevationErr == nil {
		elevation = "未提升"
		if elevated {
			elevation = "已提升"
		}
	}
	programDrive := windowsTUNUnavailable(programFilesErr)
	if programFilesErr == nil {
		programDrive = "路径非固定本机磁盘，跳过检查"
		if volume := windowsTUNLocalVolume(programFiles); volume != "" {
			programDrive = strings.ToUpper(volume)
		}
	}

	const installLabel = `%ProgramFiles%\` + windowsTUNInstallDir
	const coreSuffix = `\` + windowsTUNCoreDir + `\` + windowsTUNCoreExe
	const expectedCoreLabel = installLabel + coreSuffix
	expectedCore := filepath.Join(installDir, windowsTUNCoreDir, windowsTUNCoreExe)
	currentCoreLabel := `<当前程序目录>` + coreSuffix
	if strings.EqualFold(filepath.Clean(m.corePath), expectedCore) && programFilesErr == nil {
		currentCoreLabel = expectedCoreLabel
	}

	manual, script := windowsTUNProxyFlags()
	return []string{
		"当前运行程序：" + running,
		"当前进程管理员权限：" + elevation,
		"Program Files 本机盘符：" + programDrive,
		"预期安装目录：" + installLabel + "（" + windowsTUNPathStatus(installDir, true, programFilesErr) + "）",
		"预期程序文件：" + installLabel + `\` + windowsTUNExecutable + "（" + windowsTUNPathStatus(filepath.Join(installDir, windowsTUNExecutable), false, programFilesErr) + "）",
		"预期核心文件：" + expectedCoreLabel + "（" + windowsTUNPathStatus(expectedCore, false, programFilesErr) + "）",
		"当前核心文件：" + currentCoreLabel + "（" + windowsTUNPathStatus(m.corePath, false, nil) + "）",
		"WinINet 手动代理：" + manual,
		"WinINet 自动配置脚本：" + script,
	}
}

func windowsTUNRunningProgram(exe, installDir string) string {
	filename := "[文件名已隐藏]"
	if strings.EqualFold(filepath.Base(exe), windowsTUNExecutable) {
		filename = windowsTUNExecutable
	}
	if windowsTUNLocalVolume(exe) == "" {
		return `非固定本机磁盘或设备路径（已隐藏）\` + filename
	}
	if strings.EqualFold(filepath.Dir(exe), installDir) {
		return `%ProgramFiles%\` + windowsTUNInstallDir + `\` + filename
	}
	for _, folder := range []struct {
		id    *windows.KNOWNFOLDERID
		label string
	}{
		{windows.FOLDERID_Downloads, "下载目录"},
		{windows.FOLDERID_Desktop, "桌面目录"},
		{windows.FOLDERID_Profile, "用户目录"},
	} {
		path, err := windows.KnownFolderPath(folder.id, windows.KF_FLAG_DONT_VERIFY)
		if err == nil && path != "" && strings.HasPrefix(strings.ToLower(exe), strings.ToLower(filepath.Clean(path)+`\`)) {
			return folder.label + `（路径已隐藏）\` + filename
		}
	}
	return `其他本地目录（路径已隐藏）\` + filename
}

func windowsTUNLocalVolume(path string) string {
	volume := filepath.VolumeName(path)
	if len(volume) != 2 || volume[1] != ':' || !filepath.IsAbs(path) {
		return ""
	}
	letter := volume[0] | 0x20
	if letter < 'a' || letter > 'z' {
		return ""
	}
	if windows.GetDriveType(windows.StringToUTF16Ptr(volume+`\`)) != windows.DRIVE_FIXED {
		return ""
	}
	return volume
}

func windowsTUNPathStatus(path string, directory bool, unavailable error) string {
	if unavailable != nil {
		return windowsTUNUnavailable(unavailable)
	}
	path = filepath.Clean(path)
	volume := windowsTUNLocalVolume(path)
	if volume == "" {
		return "路径非固定本机磁盘，跳过检查"
	}
	// Read each component's attributes before descending. A junction or a
	// cloud placeholder can refer to storage that is outside the local drive.
	parent := volume + `\`
	parts := strings.Split(path[len(parent):], `\`)
	if len(parts) > 32 {
		return windowsTUNUnavailable(nil)
	}
	for i, part := range parts {
		parent = filepath.Join(parent, part)
		name, err := windows.UTF16PtrFromString(parent)
		if err != nil {
			return windowsTUNUnavailable(err)
		}
		attrs, err := windows.GetFileAttributes(name)
		if errors.Is(err, os.ErrNotExist) {
			return "缺失"
		}
		if err != nil {
			return windowsTUNUnavailable(err)
		}
		if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return "路径包含重解析点，跳过检查"
		}
		wantDirectory := i < len(parts)-1 || directory
		if (attrs&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != wantDirectory {
			return "类型不符"
		}
	}
	return "存在"
}

func windowsTUNUnavailable(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) && errno > 0 && uint64(errno) <= 0xffffffff {
		return fmt.Sprintf("无法检查，系统错误码 %d", uint64(errno))
	}
	return "无法检查"
}

func windowsTUNProxyFlags() (manual, script string) {
	flags, err := currentWindowsProxyFlags()
	if err != nil {
		status := windowsTUNUnavailable(err)
		return status, status
	}
	manual, script = "关闭", "关闭"
	if flags&windowsManualProxy != 0 {
		manual = "开启"
	}
	if flags&windowsProxyScript != 0 {
		script = "开启"
	}
	return manual, script
}
