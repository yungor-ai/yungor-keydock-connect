package diagnostics

import (
	"fmt"
	"runtime"
	"strings"
	"time"

	keydockconnect "github.com/yungor-ai/yungor-keydock-connect"
)

const localTimeFormat = "2006-01-02 15:04:05.000 -07:00"

var outcomeLabels = map[string]string{
	"start": "开始", "ok": "成功", "failed": "失败", "skipped": "跳过",
}

var proxyModeLabels = map[string]string{
	"system": "系统代理", "tun": "TUN（虚拟网卡）", "local": "仅本地代理",
}

var stageLabels = map[string]string{
	"app.start":                  "应用启动",
	"app.enrollment_load":        "读取本机设备授权",
	"app.window":                 "打开应用窗口",
	"app.shutdown":               "应用退出",
	"device":                     "设备接入",
	"codex":                      "Codex 配置",
	"codex.restore":              "恢复 Codex 配置",
	"codex.reset_login":          "重置 Codex 登录",
	"codex.launch":               "启动 Codex",
	"model":                      "模型连通",
	"proxy":                      "代理连通",
	"proxy.enable":               "启用代理",
	"proxy.disable":              "关闭代理",
	"proxy.recover":              "恢复系统代理设置",
	"proxy.subscription":         "下载 SS 订阅",
	"proxy.subscription_refresh": "刷新 SS 订阅",
	"proxy.subscription_status":  "检查 SS 订阅状态",
	"proxy.refresh":              "更新运行中的代理",
	"proxy.local_port":           "选择本地代理端口",
	"proxy.profile":              "生成代理配置",
	"proxy.core_integrity":       "校验代理核心文件",
	"proxy.core_data":            "准备代理核心运行文件",
	"proxy.core_process":         "启动代理核心进程",
	"proxy.core_job":             "接管代理核心进程生命周期",
	"proxy.core_ready":           "等待代理核心就绪",
	"proxy.settings_apply":       "应用系统代理设置",
	"proxy.settings_restore":     "还原系统代理设置",
	"proxy.worker_exit":          "代理进程退出",
	"proxy.test_local_dial":      "连接本地代理",
	"proxy.test_connect":         "建立代理隧道",
	"proxy.test_tls":             "代理隧道 TLS 握手",
	"proxy.test_https":           "SS 代理 HTTPS 测试",
	"proxy.tun_ready":            "等待 TUN 就绪",
	"proxy.tun_cleanup":          "清理 TUN 网络设置",
	"proxy.tun_adapter":          "检查 TUN 虚拟网卡",
	"proxy.tun_ipv4_address":     "检查 TUN IPv4 地址",
	"proxy.tun_default_route":    "检查 TUN 默认路由",
	"proxy.tun_mtu":              "检查 TUN MTU",
	"proxy.tun_ipv4_best":        "检查 IPv4 路由选择",
	"proxy.tun_ipv6_best":        "检查 IPv6 路由选择",
	"proxy.tun_core_ready":       "等待 TUN 代理核心就绪",
}

type errorDetail struct {
	label string
	hint  string
}

var errorDetails = map[string]errorDetail{
	"canceled":                          {"操作取消", "需要继续时，请重新发起操作。"},
	"timeout":                           {"操作超时", "检查网络和当前代理，确认服务仍可用后重试。"},
	"dns":                               {"DNS 解析失败", "检查系统 DNS 和当前代理，确认网络可以解析服务地址。"},
	"tls_certificate":                   {"TLS 证书校验失败", "核对系统时间。证书错误持续出现时，请联系服务管理员。"},
	"tls_protocol":                      {"TLS 握手失败", "核对 HTTPS 服务地址与当前代理，必要时请管理员检查服务端 TLS。"},
	"connection_refused":                {"连接被拒绝", "确认目标服务已启动，检查端口和防火墙。"},
	"connection_reset":                  {"连接被重置", "检查代理与网络是否中断，再重试连接。"},
	"network_unreachable":               {"网络不可达", "检查网络连接、默认路由和当前代理。"},
	"permission":                        {"系统拒绝访问", "核对当前账号权限与系统安全软件的拦截记录。"},
	"missing_file":                      {"所需文件缺失", "检查安装完整性或相应文件是否已被删除。"},
	"eof":                               {"连接或响应提前结束", "重试一次。若重复出现，请管理员检查上游服务和中间代理。"},
	"other":                             {"故障类型未分类", ""},
	"invalid_server_url":                {"服务地址格式无效", "核对管理员提供的 HTTPS 服务地址。"},
	"invalid_device_key":                {"设备密钥格式无效", "重新复制管理员提供给当前设备的密钥。"},
	"invalid_model_profile":             {"模型配置格式无效", "重新同步设备配置，请管理员核对分配的模型和网关地址。"},
	"invalid_device_config":             {"设备配置格式无效", "请管理员核对 KeyDock 版本及设备当前分配的配置。"},
	"invalid_model_catalog":             {"网关返回的模型清单格式无效", "请管理员检查模型网关响应和反向代理配置。"},
	"response_read_failed":              {"无法读完服务响应", "检查网络稳定性并重试，若持续失败请管理员检查服务或代理。"},
	"response_too_large":                {"服务响应超过读取上限", "请管理员检查服务返回的数据规模及响应格式。"},
	"invalid_response_encoding":         {"服务响应编码无效", "请管理员检查服务端和中间代理返回的响应编码。"},
	"model_no_completion":               {"模型流未完成", "重试模型检测。若重复出现，请管理员检查网关日志和该模型的流式响应。"},
	"tun_core_adapter":                  {"代理核心无法创建 TUN 网卡", "确认当前进程以管理员身份运行，并检查其他 VPN 或虚拟网卡是否冲突。"},
	"tun_core_interface_lookup":         {"代理核心找不到所需网络接口", "确认物理网卡已联网，停止会接管路由的其他代理后再试。"},
	"tun_core_ipv4":                     {"代理核心配置 TUN IPv4 失败", "检查现有虚拟网卡和 IPv4 路由，关闭会接管路由的其他代理后再试。"},
	"tun_core_dns":                      {"代理核心配置 TUN DNS 失败", "检查系统 DNS 策略与代理冲突，确认当前进程有权限修改网卡。"},
	"tun_core_firewall":                 {"代理核心配置防火墙失败", "核对管理员权限和安全软件拦截记录。"},
	"tun_core_monitor":                  {"代理核心无法启动网络监控", "确认物理网卡已联网，检查 VPN 和系统网络服务状态。"},
	"tun_core_initialization":           {"代理核心初始化 TUN 失败", "核对报告中的 Windows TUN 检查和同次操作的网络事件。"},
	"tun_preflight_program_files":       {"无法确认 Windows 程序目录", "核对 Windows 的 Program Files 目录和本机盘符。若报告含系统错误码，请交给管理员检查。"},
	"tun_preflight_executable_path":     {"无法确认当前程序的实际位置", "退出当前进程，从开始菜单启动已安装的 KeyDock Connect。"},
	"tun_preflight_executable_location": {"当前程序未从已安装的位置运行", "从托盘退出应用，再从开始菜单启动已安装的程序。若开始菜单中没有 KeyDock Connect，请先使用 Windows 安装包安装。"},
	"tun_preflight_core_missing":        {"已安装目录缺少代理核心", "使用官方安装程序修复安装，并检查安全软件是否隔离代理核心。"},
	"tun_preflight_core_path":           {"无法检查代理核心文件", "检查安装文件与访问权限，并核对安全软件拦截记录。"},
	"tun_preflight_core_location":       {"代理核心位置和已安装程序不匹配", "退出当前进程后，从开始菜单启动已安装的 KeyDock Connect。"},
	"tun_preflight_elevation_query":     {"无法读取当前进程的管理员权限", "请管理员根据报告中的系统错误码检查 Windows 权限查询和访问策略。"},
	"tun_preflight_elevation_required":  {"启用 TUN 需要管理员权限", "从托盘退出应用，使用同一 Windows 账号从开始菜单选择「以管理员身份运行」。"},
	"tun_preflight_proxy_flags":         {"无法读取 WinINet 代理模式", "请管理员根据系统错误码检查 Windows 代理设置的访问策略。"},
	"tun_preflight_manual_proxy":        {"Windows 手动代理已开启", "在启动手动代理的工具中关闭它，或在 Windows 代理设置中关闭手动代理后重试。"},
	"tun_preflight_proxy_script":        {"Windows 自动配置脚本已开启", "关闭 Windows 代理设置中的「使用设置脚本」。脚本由组织管理时，请先联系管理员。"},
	"tun_preflight_manual_and_script":   {"Windows 手动代理和自动配置脚本均已开启", "关闭手动代理和自动配置脚本。相关设置由组织管理时，请先联系管理员。"},
}

func renderReport(state State, events []Event, collected time.Time) string {
	var report strings.Builder
	fmt.Fprintf(&report, "KeyDock Connect 诊断报告\n报告版本：1\n应用版本：%s\n", keydockconnect.Version())
	system := map[string]string{"windows": "Windows", "darwin": "macOS"}[runtime.GOOS]
	if system == "" {
		system = runtime.GOOS
	}
	if version := osVersion(); version != "" {
		system += " " + version
	}
	fmt.Fprintf(&report, "系统：%s (%s)\n收集时间：%s\n", system, runtime.GOARCH, localTime(collected))

	mode := proxyModeLabels[state.ProxyMode]
	if mode == "" {
		mode = "已关闭"
	}
	fmt.Fprintf(&report, "\n当前状态\n设备接入：%s\nCodex 配置：%s\n代理模式：%s\nSS 订阅：%s\n",
		stateLabel(state.Paired, "已接入", "未接入"), stateLabel(state.CodexConfigured, "已配置", "未配置"),
		mode, stateLabel(state.SubscriptionAssigned, "已分配", "未分配"))
	if !state.SubscriptionCheckedAt.IsZero() {
		fmt.Fprintf(&report, "最近订阅检查：%s\n", localTime(state.SubscriptionCheckedAt))
	}
	if !state.SubscriptionUpdatedAt.IsZero() {
		fmt.Fprintf(&report, "最近订阅更新：%s\n", localTime(state.SubscriptionUpdatedAt))
	}
	if state.SubscriptionRefreshFailed {
		report.WriteString("最近订阅刷新：失败\n")
	}
	report.WriteString("\n最近失败\n")
	failed := false
	for i := len(events) - 1; i >= 0; i-- {
		event := events[i]
		if event.Outcome == "failed" {
			writeEvent(&report, event)
			hint := failureHint(event)
			if event.HTTPStatus == 0 && (event.ErrorClass == "" || event.ErrorClass == "other") &&
				(event.Stage == "proxy" || event.Stage == "proxy.enable") {
				detailedHint := false
				for _, detail := range proxyFailureDetails(events[:i], event) {
					writeEvent(&report, detail)
					if !detailedHint && (detail.HTTPStatus != 0 || errorDetails[detail.ErrorClass].hint != "") {
						hint = failureHint(detail)
						detailedHint = true
					}
				}
			}
			fmt.Fprintf(&report, "建议：%s\n", hint)
			failed = true
			break
		}
	}
	if !failed {
		report.WriteString("近期没有失败记录。\n")
	}
	writeWindowsTUN(&report, state.WindowsTUN)

	fmt.Fprintf(&report, "\n近期事件（%d 条）\n", len(events))
	for _, event := range events {
		writeEvent(&report, event)
	}
	if len(events) == 0 {
		report.WriteString("暂无诊断事件。\n")
	}
	return report.String()
}

func proxyFailureDetails(before []Event, outer Event) []Event {
	var details []Event
	for i := len(before) - 1; i >= 0 && len(details) < 2; i-- {
		event := before[i]
		if event.Stage == outer.Stage || outer.Time.Sub(event.Time).Milliseconds() > outer.DurationMS {
			break
		}
		if event.Outcome == "failed" && strings.HasPrefix(event.Stage, "proxy.") {
			details = append(details, event)
		}
	}
	return details
}

func stateLabel(state bool, enabled, disabled string) string {
	if state {
		return enabled
	}
	return disabled
}

func localTime(value time.Time) string { return value.Local().Format(localTimeFormat) }

func writeEvent(report *strings.Builder, event Event) {
	fmt.Fprintf(report, "%s  %s %s [%s] | %d ms", localTime(event.Time), outcomeLabels[event.Outcome],
		stageLabels[event.Stage], event.Stage, event.DurationMS)
	if mode := proxyModeLabels[event.ProxyMode]; mode != "" {
		fmt.Fprintf(report, " | 模式：%s", mode)
	}
	if event.HTTPStatus != 0 {
		fmt.Fprintf(report, " | HTTP %d", event.HTTPStatus)
	}
	if reason := errorDetails[event.ErrorClass].label; reason != "" {
		fmt.Fprintf(report, " | 原因：%s (%s)", reason, event.ErrorClass)
	} else if event.Outcome == "failed" && event.HTTPStatus == 0 && event.SystemError == 0 {
		report.WriteString(" | 原因：未记录")
	}
	if event.SystemError != 0 {
		fmt.Fprintf(report, " | 系统错误码 %d", event.SystemError)
	}
	if event.Outcome == "failed" {
		report.WriteString(" | 级别：错误")
	}
	report.WriteByte('\n')
}

func failureHint(event Event) string {
	if hint := errorDetails[event.ErrorClass].hint; hint != "" {
		return hint
	}
	switch {
	case event.Stage == "device" && (event.HTTPStatus == 401 || event.HTTPStatus == 403):
		return "核对服务地址和设备密钥，请管理员确认当前设备授权仍然有效。"
	case event.Stage == "device" && event.HTTPStatus == 404:
		return "核对服务地址，请管理员确认设备接入接口和服务端版本。"
	case event.Stage == "device" && event.HTTPStatus == 409:
		return "请管理员核对分配给该设备的模型 Key 和 SS 订阅。"
	case event.HTTPStatus == 429:
		return "等待后再试。若持续遇到限流，请管理员核对当前配额和服务状态。"
	case event.HTTPStatus >= 500:
		return "请管理员按报告的时间、失败阶段和 HTTP 状态码检查服务端或上游代理。"
	case event.Stage == "model":
		return "核对分配的模型与当前 Codex 配置，请管理员确认模型和网关可用。"
	case event.Stage == "proxy.subscription" || event.Stage == "proxy.subscription_refresh" || event.Stage == "proxy.subscription_status":
		return "请管理员确认 SS 订阅仍然有效，再重新检查接入。"
	case event.ProxyMode == "tun" || strings.HasPrefix(event.Stage, "proxy.tun_"):
		return "核对 TUN 检查结果、管理员权限和当前网络路由，再重新启用 TUN。"
	case event.Stage == "proxy" || strings.HasPrefix(event.Stage, "proxy.test_"):
		return "核对系统时间、SS 订阅和当前代理，再重新检查接入。"
	default:
		return "重试当前操作。若失败持续，请将报告交给管理员核对失败阶段和错误码。"
	}
}
