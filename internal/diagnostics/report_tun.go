package diagnostics

import (
	"fmt"
	"regexp"
	"strings"
)

const (
	installedDirectory = `%ProgramFiles%\\KeyDock Connect`
	checkUnavailable   = `无法检查(?:，系统错误码 [0-9]{1,10})?`
	filePresence       = `（(?:存在|缺失|类型不符|路径非固定本机磁盘，跳过检查|路径包含重解析点，跳过检查|` + checkUnavailable + `)）`
)

// The Windows collector only provides fixed placeholders and status values.
// Validate the report rows too so no caller can include a raw path or setting.
var windowsTUNValues = map[string]*regexp.Regexp{
	"当前运行程序": regexp.MustCompile(`^(?:(?:` + installedDirectory +
		`|(?:下载|桌面|用户|其他本地)目录（路径已隐藏）|非固定本机磁盘或设备路径（已隐藏）)\\(?:KeyDockConnect\.exe|\[文件名已隐藏\])|` + checkUnavailable + `)$`),
	"当前进程管理员权限":          regexp.MustCompile(`^(?:已提升|未提升|` + checkUnavailable + `)$`),
	"Program Files 本机盘符": regexp.MustCompile(`^(?:[A-Z]:|路径非固定本机磁盘，跳过检查|` + checkUnavailable + `)$`),
	"预期安装目录":             regexp.MustCompile(`^(?:` + installedDirectory + filePresence + `|` + checkUnavailable + `)$`),
	"预期程序文件":             regexp.MustCompile(`^(?:` + installedDirectory + `\\KeyDockConnect\.exe` + filePresence + `|` + checkUnavailable + `)$`),
	"预期核心文件":             regexp.MustCompile(`^(?:` + installedDirectory + `\\core\\mihomo\.exe` + filePresence + `|` + checkUnavailable + `)$`),
	"当前核心文件":             regexp.MustCompile(`^(?:(?:` + installedDirectory + `|<当前程序目录>)\\core\\mihomo\.exe` + filePresence + `|` + checkUnavailable + `)$`),
	"WinINet 手动代理":       regexp.MustCompile(`^(?:开启|关闭|` + checkUnavailable + `)$`),
	"WinINet 自动配置脚本":     regexp.MustCompile(`^(?:开启|关闭|` + checkUnavailable + `)$`),
}

func writeWindowsTUN(report *strings.Builder, rows []string) {
	written := make(map[string]bool, len(windowsTUNValues))
	for _, row := range rows {
		label, value, found := strings.Cut(row, "：")
		allowed := windowsTUNValues[label]
		if !found || written[label] || allowed == nil || !allowed.MatchString(value) {
			continue
		}
		if len(written) == 0 {
			report.WriteString("\nWindows TUN 检查\n")
		}
		fmt.Fprintf(report, "%s：%s\n", label, value)
		written[label] = true
	}
}
