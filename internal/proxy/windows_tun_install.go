package proxy

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const (
	windowsTUNInstallDir = "KeyDock Connect"
	windowsTUNExecutable = "KeyDockConnect.exe"
	windowsTUNCoreDir    = "core"
	windowsTUNCoreExe    = "mihomo.exe"
)

type tunPreflightError struct {
	tunStartupError
	cause error
}

func (e tunPreflightError) Unwrap() error { return e.cause }

var (
	errTUNProgramFiles = tunStartupError{
		"tun_preflight_program_files", "无法确认 Windows 的 Program Files 目录。请导出诊断日志交给管理员检查。",
	}
	errTUNExecutablePath = tunStartupError{
		"tun_preflight_executable_path", "无法确认当前 KeyDock Connect 的程序路径。请导出诊断日志交给管理员检查。",
	}
)

// The pinned core runs with administrator privileges in TUN mode. Require
// both the application and its core to resolve to the fixed installation tree.
func checkTUNInstallPaths(programFiles, executable, corePath string) error {
	programFiles, err := filepath.EvalSymlinks(programFiles)
	if err != nil {
		return tunPreflightError{errTUNProgramFiles, err}
	}
	executable, err = filepath.EvalSymlinks(executable)
	if err != nil {
		return tunPreflightError{errTUNExecutablePath, err}
	}
	installDir := filepath.Join(programFiles, windowsTUNInstallDir)
	if !strings.EqualFold(filepath.Dir(executable), installDir) {
		return tunStartupError{"tun_preflight_executable_location", "当前运行的程序不在 KeyDock Connect 的标准安装目录。请从托盘退出，再从开始菜单打开。尚未安装时，请到 KeyDock 的「软件下载」下载安装包。"}
	}
	core, err := filepath.EvalSymlinks(corePath)
	if errors.Is(err, os.ErrNotExist) {
		return tunPreflightError{tunStartupError{"tun_preflight_core_missing", "安装目录缺少 TUN 所需的代理核心（core\\mihomo.exe）。请使用 Windows 安装包修复，或让管理员检查隔离记录。"}, err}
	}
	if err != nil {
		return tunPreflightError{tunStartupError{"tun_preflight_core_path", "无法确认代理核心的文件路径。请导出诊断日志，让管理员检查安装目录。"}, err}
	}
	if !strings.EqualFold(core, filepath.Join(installDir, windowsTUNCoreDir, windowsTUNCoreExe)) {
		return tunStartupError{"tun_preflight_core_location", "代理核心不在标准安装目录。请使用 Windows 安装包修复，或让管理员检查安装目录。"}
	}
	return nil
}
