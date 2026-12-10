package diagnostics

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestExportRetainsBoundedSafeHistoryAcrossRestarts(t *testing.T) {
	dir := t.TempDir()
	log := New(dir)
	for i := 0; i < 205; i++ {
		log.Record("device", "ok", time.Duration(i)*time.Millisecond, nil, 0)
	}
	const private = "secret-profile-token"
	testErr := &url.Error{Op: "POST", URL: "https://private.example/" + private,
		Err: &net.DNSError{Err: private, Name: "private.example"}}
	log.Record("proxy.subscription", "failed", 42*time.Millisecond, testErr, 403)
	log.Record("proxy.test_https", "failed", 50*time.Millisecond, fmt.Errorf("%s: %w", private, context.DeadlineExceeded), 0)
	log.Record(private, "failed", 0, testErr, 0)
	log.Record("device", private, 0, testErr, 0)

	report := exportReport(t, New(dir), State{Paired: true})
	if strings.Contains(report, private) || strings.Contains(report, "private.example") {
		t.Fatal("export includes private error text or URL")
	}
	requireReportText(t, report, "KeyDock Connect 诊断报告\n", "报告版本：1", "应用版本：", "系统：", "收集时间：",
		"设备接入：已接入", "近期事件（200 条）")
	overview, history, _ := strings.Cut(report, "近期事件（200 条）\n")
	requireReportText(t, overview, "最近失败", "失败 SS 代理 HTTPS 测试 [proxy.test_https]", "建议：", "(timeout)")
	events := strings.Split(strings.TrimSpace(history), "\n")
	if len(events) != 200 {
		t.Fatalf("expected 200 history entries, got %d", len(events))
	}
	requireReportText(t, events[0], "成功 设备接入 [device] | 7 ms")
	requireReportText(t, events[198], "失败 下载 SS 订阅 [proxy.subscription] | 42 ms", "HTTP 403", "(dns)")
	requireReportText(t, events[199], "失败 SS 代理 HTTPS 测试 [proxy.test_https] | 50 ms", "(timeout)")
}

func TestExportFiltersUnrecognizedStoredFields(t *testing.T) {
	dir := t.TempDir()
	raw := `[{"time":"2026-11-25T03:00:00Z","stage":"device","outcome":"ok","duration_ms":1,"detail":"private-field"},
{"time":"2026-11-25T03:00:00Z","stage":"model","outcome":"failed","duration_ms":11,"error_class":"private-class"},
{"time":"2026-11-25T03:00:00Z","stage":"private-stage","outcome":"ok","duration_ms":1}]`
	if err := os.WriteFile(filepath.Join(dir, historyName), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	report := exportReport(t, New(dir), State{ProxyMode: "private-mode"})
	if strings.Contains(report, "private") {
		t.Fatal("export includes unrecognized diagnostic fields")
	}
	requireReportText(t, report, "成功 设备接入 [device]", "失败 模型连通 [model]", "近期事件（2 条）")
}

type classifiedError string

func (e classifiedError) Error() string           { return "private diagnostic source" }
func (e classifiedError) DiagnosticClass() string { return string(e) }

func TestTUNDiagnosticsKeepOnlyKnownClasses(t *testing.T) {
	dir := t.TempDir()
	log := New(dir)
	log.Record("proxy.tun_ready", "failed", 0, fmt.Errorf("private context: %w", classifiedError("tun_core_adapter")), 0)
	log.Record("proxy.tun_mtu", "failed", 0, classifiedError("private-field"), 0)
	log.Record("proxy.tun_core_ready", "failed", 0, context.DeadlineExceeded, 0)
	log.Record("proxy.tun_ready", "failed", 0, classifiedError("tun_core_interface_lookup"), 0)
	log.Record("proxy.enable", "failed", 0, classifiedError("tun_preflight_core_missing"), 0)

	report := exportReport(t, New(dir), State{})
	if strings.Contains(report, "private") {
		t.Fatal("the exported TUN failure exposed untrusted text")
	}
	requireReportText(t, report, "近期事件（5 条）", "(tun_core_adapter)", "(tun_core_interface_lookup)",
		"(tun_preflight_core_missing)", "[proxy.tun_mtu] | 0 ms | 原因：故障类型未分类 (other)",
		"[proxy.tun_core_ready] | 0 ms | 原因：操作超时 (timeout)")
}

func TestExportProxyOperationKeepsRequestedModeAndNativeCode(t *testing.T) {
	dir := t.TempDir()
	log := New(dir)
	err := fmt.Errorf("private path %w", syscall.Errno(1234))
	log.RecordProxyResult("proxy.enable", time.Now(), "tun", err)
	log.RecordProxyResult("proxy.disable", time.Now(), "private-mode", nil)
	report := exportReport(t, New(dir), State{})
	if strings.Contains(report, "private") {
		t.Fatal("export includes arbitrary mode or native error text")
	}
	overview, history, _ := strings.Cut(report, "近期事件（2 条）\n")
	for _, section := range []string{overview, history} {
		requireReportText(t, section, "失败 启用代理 [proxy.enable]", "模式：TUN（虚拟网卡）", "系统错误码 1234")
	}
}

func TestExportSummarizesSpecificProxyFailuresAndWindowsChecks(t *testing.T) {
	log := New(t.TempDir())
	log.Record("proxy.test_local_dial", "failed", 0, context.Canceled, 0)
	log.Record("proxy", "start", 0, nil, 0)
	log.Record("proxy.test_connect", "failed", 0, nil, 502)
	log.Record("proxy.test_https", "failed", 0, errors.New("private context"), 0)
	log.Record("proxy", "failed", time.Minute, errors.New("private result"), 0)
	state := State{
		SubscriptionCheckedAt: time.Now(), SubscriptionUpdatedAt: time.Now(), SubscriptionRefreshFailed: true,
		WindowsTUN: []string{
			`当前运行程序：下载目录（路径已隐藏）\KeyDockConnect.exe`,
			"当前进程管理员权限：无法检查，系统错误码 5",
			"Program Files 本机盘符：C:",
			`预期安装目录：%ProgramFiles%\KeyDock Connect（存在）`,
			`预期程序文件：%ProgramFiles%\KeyDock Connect\KeyDockConnect.exe（存在）`,
			`预期核心文件：%ProgramFiles%\KeyDock Connect\core\mihomo.exe（缺失）`,
			`当前核心文件：<当前程序目录>\core\mihomo.exe（路径非固定本机磁盘，跳过检查）`,
			"WinINet 手动代理：开启",
			"WinINet 自动配置脚本：关闭",
			`当前运行程序：C:\Users\private-name\KeyDockConnect.exe`,
			"WinINet 自动配置脚本：https://private-config.example/",
			"WinINet 手动代理：开启\nprivate-injected-row",
			"private-label：C:",
		},
	}
	report := exportReport(t, log, state)
	if strings.Contains(report, "private") {
		t.Fatal("report includes an arbitrary support detail")
	}
	overview, snapshot, _ := strings.Cut(report, "Windows TUN 检查\n")
	requireReportText(t, overview, "最近失败", "失败 代理连通 [proxy]", "[proxy.test_connect]", "[proxy.test_https]", "HTTP 502",
		"最近订阅检查：", "最近订阅更新：", "最近订阅刷新：失败")
	if strings.Contains(overview, "[proxy.test_local_dial]") {
		t.Fatal("summary includes an unrelated failure before the latest check started")
	}
	requireReportText(t, snapshot, state.WindowsTUN[:9]...)
}

func TestDiagnosticClassKeepsTypedCauseOfResponseFailure(t *testing.T) {
	log := New(t.TempDir())
	log.Record("device", "failed", 0, errors.Join(classifiedError("response_read_failed"), context.DeadlineExceeded), 0)
	log.Record("device", "failed", 0, classifiedError("invalid_device_config"), 0)
	report := exportReport(t, log, State{})
	requireReportText(t, report, "(timeout)", "(invalid_device_config)")
	if strings.Contains(report, "(response_read_failed)") {
		t.Fatal("report describes the wrapper instead of its typed cause")
	}
}

func exportReport(t *testing.T, log *Log, state State) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "report.txt")
	if err := log.Export(path, state); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func requireReportText(t *testing.T, report string, excerpts ...string) {
	t.Helper()
	for _, excerpt := range excerpts {
		if !strings.Contains(report, excerpt) {
			t.Errorf("report is missing %q", excerpt)
		}
	}
}
