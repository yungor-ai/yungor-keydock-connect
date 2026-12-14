# KeyDock Connect · KeyDock 接入助手

Windows x64 和 macOS Apple Silicon 原生桌面客户端。员工填写 KeyDock 服务地址和分配给本机的设备接入密钥，助手会领取个人模型配置和代理订阅（VLESS + REALITY、Hysteria2 或 Shadowsocks 2022），更新 Codex，并在窗口中显示测试结果。

Windows 安装包可在 KeyDock 服务的 `/software` 下载。安装需要管理员批准，程序会安装到 `%ProgramFiles%\KeyDock Connect`。安装完成后，从 Windows 开始菜单打开 **KeyDock Connect**。跨平台版本的 Windows 安装包、免安装 ZIP 和 Apple Silicon DMG 会在同一个 GitHub Release 提供。[公开发布页](https://github.com/yungor-ai/yungor-keydock-connect/releases/latest)

## 首次接入

1. 管理员在 KeyDock 的「设备」详情中签发 **Device Key**，将 HTTPS 服务地址和设备密钥交给员工。服务端需要支持 `POST /api/connect/v1/device`。早期的 KeyDock v1.9.0 缺少此接口。
2. 安装并打开 **KeyDock 接入助手**。在「设备接入」填写上述两项，点击 **连接并测试**。服务器地址示例为 `https://keydock.example.com`。助手会自动获取分配给设备的模型名称、模型 Key 和可用的代理订阅。
3. 在「连接检查」点击 **查看详情**，展开设备接入和网络访问的分项结果。后续可点击 **重新检查接入**，使用已保存的设备授权复查。助手会核对 Codex 实际使用的本地配置，向配置的模型发出一条简短请求，并用临时代理核心验证代理节点的 HTTPS 连通性。模型测试可能产生少量用量。仅开通模型的设备会显示跳过代理检测。
4. 需要使用 Codex 时，打开已安装的桌面版或在新终端运行 `codex`。已有 Codex 进程请完全退出再打开。客户端需支持 Responses API 与命令凭据助手。需要让应用流量经过代理时，按相应平台的说明启用。

同时分配多个代理节点时，连接检查依次优先验证 VLESS + REALITY、Hysteria2、Shadowsocks 2022。日常代理按订阅规则分流。

「网络访问检测」显示 Google 连通性，以及当前网络路径的公网 IPv4 与 KeyDock 服务端 IPv4 的比较结果。如果其中一端没有查到 IPv4，窗口会提示原因。切换网络后可点击 **重新检测网络**。

后续可直接使用同一台电脑保存的设备授权重新同步。管理员轮换设备接入密钥或更换服务器地址后，请填写对应的新密钥。个人模型 Key 轮换后，再同步即可更新 Codex。[Codex 安装指南](https://developers.openai.com/codex/quickstart/) · [KeyDock 服务端设备接入说明](https://github.com/yungor-ai/yungor-keydock/blob/main/docs/device-connect.md)

接入后，窗口标题区显示设备名和设备绑定的 KeyDock 账号。账号使用已设置的用户名，自动编号账号使用用户姓名。服务端还未提供可显示的账号名时，窗口只显示设备名。服务端升级后，已接入的设备点击一次 **连接并测试** 即可同步账号。

首次接入使用服务端下发的默认模型。服务端未指定时使用客户端兼容默认 `gpt-6.2-sol`。更新前保存但未记录默认来源的设备可重新连接以核对来源。同一个 KeyDock 网关重新连接时，助手会保留你在 Codex 中改选的本机模型。「Codex 配置」显示本机配置结果，「模型连通」单独显示实际请求结果。

接入后，在「本机默认模型」点击 **查看模型**，选择网关公布的模型，再点击 **保存模型** 更新本机 Codex 配置。需要验证所选模型时，展开「连接检查」并点击 **重新检查接入**。

在「本机默认模型」展开后点击 **模型检测…**，可查看当前网关公布的模型及其最近一次 Responses 文本检测结果。点击 **刷新列表** 只更新清单。网关明确声明不支持 Responses 文本调用或在 Codex 清单中隐藏的模型会跳过检测，也不会出现在默认模型选项中。网关未明确声明文本能力时，已知的生图模型会显示为「已跳过」，仍可选择和保存。

点击 **检测全部** 会用当前设备授权依次向可检测的模型发送简短的文本请求，消耗少量模型用量。可以随时停止，关闭弹窗也会停止检测。已完成的结果在本次运行期间保留。

### 在 Codex 对话中生成或编辑图片

升级后在 Connect 点一次 **连接并测试**，再重启 Codex 或打开新对话。例如输入「生成一张海边灯塔的插画，保存为 lighthouse.png 并显示出来」。改图前，将原图和可选遮罩复制到图片目录，用相对路径指定输入，并为结果取一个新文件名。

Connect 在本机 Codex 配置中注册 `keydock-connect` MCP 服务，提供 `generate_image` 和 `edit_image`，沿用设备的模型 Key。图片调用会产生网关用量，「重新检查接入」只测试文本请求。

macOS 的默认图片目录是 `~/Library/Application Support/Yungor/KeyDockConnectImages`，Windows 是 `%APPDATA%\Yungor\KeyDockConnectImages`。MCP 只在该目录读写，仅创建新文件。需要在指定项目目录操作时，在启动 Codex 的环境中设置 `KEYDOCK_IMAGE_WORKSPACE` 为已存在的独立目录的绝对路径，然后从该环境重新启动 Codex。系统盘根目录、用户主目录、Codex 配置目录和 Connect 凭据目录不能用作图片目录。 保存图片需要支持硬链接的文件系统，例如 APFS 或 NTFS。

## 检查更新

填写 KeyDock 服务地址后，在窗口底部的「更多操作」菜单选择 **检查更新**。找到新版时，选择 **在线更新**，助手会核验 GitHub 官方发布的摘要，并从该 KeyDock 服务下载安装包。检查和下载使用所填的 HTTPS 地址，无需填写 Device Key。同一菜单中的 **软件下载** 可直接打开该地址对应的软件下载页。

安装前，助手会关闭自己启动的代理。Windows 会打开安装程序，按系统提示批准并完成安装。若从 Windows 免安装版切换到安装版，请在新版里点一次 **连接并测试**，更新 Codex 的凭据助手路径。macOS 会替换已安装的应用并重新打开，当前账号需要能写入应用所在目录。设备授权会继续使用。

## macOS Apple Silicon

1. 在运行 macOS 13 或更新版本的 Apple Silicon Mac 上，使用正式签名并经 Apple 公证的 `KeyDockConnect-macos-arm64.dmg`。将 **KeyDock Connect** 拖到「应用程序」，再从「应用程序」打开。
2. 填写设备授权并点击 **连接并测试**。设备资料及 Codex 恢复记录在本机加密保存，加密密钥由当前 macOS 用户的钥匙串保护。移动应用后重新连接，以便更新 Codex 的凭据助手路径。
3. 已分配代理订阅的设备可以在「网络代理」选择代理模式。首次启用时，如果 macOS 打开后台项目设置，请允许 KeyDock Connect 在后台运行。助手会继续刚才的启用操作。
   - **系统代理**。点击 **启用系统代理**，助手会为当前网络自动设置 HTTP、HTTPS 和 SOCKS 代理。关闭系统代理或退出助手时会恢复原设置。
   - **TUN（虚拟网卡）**。选择该模式并点击 **启用 TUN**。TUN 通过 IPv4 虚拟网卡按订阅规则分流，并为公网域名临时启用 Mihomo DNS。已有 VPN 的域名专用 DNS 继续由 macOS 选择。如果其他 VPN 或 TUN 已接管互联网路由，助手会阻止启用。请先在原工具中断开连接，再重试。
4. 选择另一种代理模式后，点击右侧按钮确认切换。关闭窗口后代理继续运行，可从菜单栏重新打开助手。点击 **关闭 TUN** 或退出接入助手时，助手会清理虚拟网卡、路由和临时 DNS。可从菜单栏选择 **退出接入助手**，或在窗口中按 `⌘Q` 退出。
5. 遇到连接错误时，可导出诊断日志。移除接入助手前，可在窗口底部的「更多操作」中选择 **恢复原 Codex 配置**。

升级时请用新版替换「应用程序」中的旧版。首次启用代理时，助手会检查并更新空闲的后台服务。如果提示另一会话正在使用，请先在对应的 macOS 账号中关闭 KeyDock 代理，再回到当前账号启用。

## Windows 代理模式和订阅刷新

- **系统代理**是默认模式。使用 Windows 系统代理设置的应用按订阅规则分流，普通 Windows 用户可在接入设备并取得代理订阅后启用。
- **TUN（虚拟网卡）**通过 Windows 路由接管 IPv4 流量，并在 KeyDock 虚拟网卡上设置 DNS。浏览器访问 Google 等代理网站时，内核保留域名并按订阅规则转发，需要查询公网地址时使用加密 DNS。关闭 TUN 后，Windows 恢复使用原网卡的 DNS。TUN 运行期间暂停 IPv6 连接，避免流量绕开虚拟网卡。使用 `KeyDockConnect-Setup-windows-x64.exe` 安装后，从托盘退出助手，在开始菜单搜索 **KeyDock Connect**，右键选择「更多」→「以管理员身份运行」，并使用当前 Windows 账号。随后选择 **TUN（虚拟网卡）** 并点击 **启用 TUN**。若 Windows 已开启其他手动代理或代理设置脚本，请先在原工具中关闭。
- 选择代理模式后，点击右侧按钮应用。启用所选模式后，可在应用中复测实际请求，例如在 Codex 中重新试一次图片操作。
- 启用代理时立即获取订阅。代理运行期间每小时检查一次，窗口收至托盘后也继续。配置有变化时会重载代理内核，现有连接可能短暂中断。
- **最近更新时间**以 Windows 本地时间显示到秒。成功启用代理或刷新订阅后更新时间，订阅内容相同也记录这次成功检查。当前订阅首次成功前显示「尚未更新」。关闭代理或重启助手后保留上次成功时间，刷新失败时另有提示。订阅下载或校验失败时继续使用原配置。

如果启用 TUN 失败，请查看弹窗指出的阶段，再从「更多操作」菜单选择 **导出诊断日志**。文本报告会核对当前运行的程序、标准安装目录及盘符、代理核心文件、当前进程的管理员权限，以及 Windows 手动代理和代理脚本的开关。若已进入虚拟网卡初始化，近期事件还会记录内置核心报错或未通过的网卡、IPv4 地址、路由、MTU 等检查。

## Windows 代理连通失败

「代理连通」失败时，在该项下方查看排查提示。检测到本机时钟比 KeyDock 服务端快或慢超过 30 秒时，助手会指出偏差方向。点击 **打开时间设置**，在 Windows 的「日期和时间」页面点 **立即同步**，再点 **重新检查接入**。以管理员身份运行助手时，从开始菜单打开 Windows 设置。企业托管电脑请沿用管理员指定的时间源。

如果 Clash 等其他代理工具同时启用了 TUN（虚拟网卡），可在对应工具里暂时关闭 TUN 或退出该工具，再复测。仍然失败时，导出诊断日志交给管理员。

## 导出诊断日志

已接入的设备可展开「连接检查」，点击 **重新检查接入** 复现接入问题，或点击 **重新检测网络** 复现网络问题。随后在窗口底部的「更多操作」菜单中选择 **导出诊断日志**。保存后的 `.txt` 文件可直接用记事本或文本编辑器查看。即使没有复现，Windows 报告也会核对导出时的 TUN 安装和权限状态。同一菜单中的 **打开 Codex 配置文件夹** 可定位本机配置。

报告包含客户端和操作系统版本、当前连接状态、最近失败的原因和排查方向，以及最近 200 条设备授权、Codex 配置、模型和代理事件。近期事件包含阶段、耗时、错误类别和可取得的 HTTP 或系统错误码。报告省略设备密钥、API Key、订阅地址和配置内容。诊断事件保存在本机，导出后由员工自行分享。

## Windows 托盘与恢复

- 托盘可用时，关闭窗口后助手继续运行，可通过右下角托盘图标重新打开窗口或退出。Windows 可能将图标收在「显示隐藏的图标」中。托盘暂不可用时，关闭窗口会退出助手并清理它启动的代理。
- 退出助手会关闭它启动的代理。系统代理模式会恢复它接管的 Windows 用户代理设置，TUN 模式会清理它创建的路由。再次启用 TUN 时，可复用已停止转发的 `KeyDockTun` 网卡。若提示网卡未空闲或发生名称冲突，请重启 Windows 后复测。提示持续时，请联系管理员检查该网卡。
- 「更多操作」里的 **恢复原 Codex 配置** 会撤销助手管理的提供商和模型设置。助手保留其他提供商、现有登录凭据以及后续添加的项目设置。卸载前请从托盘退出，卸载程序会尝试恢复当前管理员账号的配置。多账号共用时，请先在各账号内恢复配置并退出助手。
- 恢复失败或助手程序缺失时，可以确认继续卸载。Codex 可能仍引用助手，Windows 系统代理也可能需要手动调整。使用 `/SUPPRESSMSGBOXES` 的静默卸载默认在恢复失败时停止。管理员可添加 `/KEYDOCKCONTINUEONRESTOREFAILURE` 明确允许继续。
- 设备密钥和服务端返回的个人资料由 Windows 当前用户的 DPAPI 加密保存。从免安装版改用正式安装包时，先退出旧副本，从开始菜单打开新版助手，再点击 **连接并测试**，让 Codex 使用新位置的凭据助手。
- 从旧版用户目录安装迁移时，先退出旧版，再直接安装到 Program Files。安装包会保留旧版及其卸载项。从安装完成提示中的路径打开新版并点击 **连接并测试**，更新 Codex 使用的助手路径。日后运行旧版卸载器可能恢复共享的 Codex 配置并清除设备授权，请备好设备密钥并在新版中重新连接。已装在 Program Files 的版本可退出后直接覆盖升级。

## 重新登录 Codex

如果只想撤销接入并保留原登录，请先使用「更多操作」里的 **恢复原 Codex 配置**。原备份丢失、接入设置被改动或需要重新登录时，可在 Windows 和 macOS 使用独立的 **重置 Codex 登录…**。即使恢复按钮不可用，也能打开重置确认框。

1. 保存工作并完全退出 Codex，关闭正在使用 Codex 的终端和编辑器。
2. 在 Connect 底部选择「更多操作」→「重置 Codex 登录…」。核对确认框里的配置目录（默认为用户主目录下的 `.codex`，也可由 `CODEX_HOME` 指定）。同一目录的 CLI 和编辑器扩展共享登录。默认选择取消。
3. 确认后，助手会先备份需要修改的 `config.toml`，解除该目录中的 KeyDock 模型和生图接入，再清除保存的 Codex 登录信息。登录文件不备份。聊天记录、项目设置、Connect 设备授权和代理状态保留。
4. 重新打开 Codex，使用自己的账号或 API Key 登录。以后要再次使用 KeyDock，再到 Connect 点击 **连接并测试**。

默认文件模式只删除当前目录的 `auth.json`。使用 `keyring` 或 `auto` 时，助手调用 [Codex 官方退出命令](https://developers.openai.com/codex/cli/reference/#codex-logout)，这可能撤销对应的会话授权。请以普通用户身份运行助手并确保能找到 Codex CLI。环境变量、其他提供商、浏览器登录及组织强制的登录策略仍可能影响登录方式。有关凭据存储的细节可参阅 [Codex 登录文档](https://developers.openai.com/codex/auth/)。

配置损坏、目录不明确或备份失败时，助手会停止，避免误删。若提示配置已处理但退出未完成，请完全退出 Codex 后重试。无法解密或属于其他目录的 Connect 恢复记录会保留，如后续重新接入或卸载报错，请联系管理员核对系统账号和 `CODEX_HOME`。

## Codex 配置历史

点击 **连接并测试** 或 **保存模型** 时，Connect 会在覆盖 `config.toml` 前，将文件原文保存到同一目录的 `config.toml.keydock-backup-日期-时间`。保存期间遇到 Codex 或编辑器写入时，Connect 会自动重新合并一次，然后备份并完成保存。备份失败时保留当前配置。

要恢复某个历史版本，从 Connect 底部的「更多操作」选择 **打开 Codex 配置文件夹**。先留存当前的 `config.toml`，再将选中的备份复制为 `config.toml`。如果备份指向旧 KeyDock 网关，请先在 Connect 中使用对应的设备授权执行 **连接并测试**。

## 构建

使用 `go.mod` 指定的 Go 工具链。设备连接、模型测试、代理测试都有独立的合成数据回归。

### macOS

在 Apple Silicon Mac 上安装 Go、Python 3 和 Xcode 命令行工具，在仓库根目录运行以下命令。

```sh
go vet ./...
bash packaging/build-macos.sh
KEYDOCK_TEST_CORE="$PWD/dist/macos/KeyDock Connect.app/Contents/Resources/core/mihomo" go test -race ./...
cd dist/macos
shasum -a 256 -c SHA256SUMS.txt
```

构建产物包含原生 `.app`、DMG 和 SHA-256 检查文件。应用使用 ad-hoc 签名供本机验证。

正式构建先验证上游 Mihomo，再签署并将签名后的摘要编入应用。随后签署应用和 DMG，完成 Apple 公证并将公证票据附到 DMG。[Apple 分发签名说明](https://developer.apple.com/documentation/xcode/creating-distribution-signed-code-for-the-mac/) · [Apple 公证说明](https://developer.apple.com/documentation/security/notarizing-macos-software-before-distribution)

### Windows

原生窗口使用 Walk 和 Win32 系统控件。

```sh
go test -race ./...
go vet ./...
mkdir -p dist/app
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags="-H=windowsgui -s -w" -o dist/app/KeyDockConnect.exe ./cmd/keydock-connect
python3 scripts/package-core.py dist/app
```

在已安装 Inno Setup 的 Windows 电脑上，从仓库根目录运行 `./packaging/build-installer.ps1`。Windows CI 配置了系统代理测试、TUN 路由恢复检查和安装包验收。正式安装包和 SHA-256 校验文件随 GitHub Release 发布。代理内核、离线分流数据和第三方许可包含在安装包中。

## 双平台发布

Windows 和 macOS 共用根目录的 `VERSION`。从默认分支上的发布提交推送与版本一致的 `vX.Y.Z` 标签。GitHub Actions 会在两端测试通过、macOS 安装包完成签名和公证后创建同一个 Release，包含 Windows x64 安装程序、Windows x64 免安装 ZIP、Apple Silicon DMG 和覆盖三个文件的 `SHA256SUMS.txt`。

首次发布前，将 GitHub Actions 的 `macos-release` 环境限定为版本标签，并要求发布负责人审批，或用仓库标签规则限制 `v*` 标签的创建、更新和删除。签名步骤同时绑定以下两套各 5 个环境 Secret，实际只需完整配置其中一套：`MACOS_*` 用 App Store Connect 团队 API Key 公证，`APPLE_*` 用 Apple ID 的 App 专用密码公证。证书均需为 **Developer ID Application**，包含私钥。两套混用或残缺时，签名脚本会在创建钥匙串之前拒绝运行。

| Secret | 内容 |
| --- | --- |
| `MACOS_DEVELOPER_ID_P12_BASE64` | Developer ID Application `.p12` 的 Base64 |
| `MACOS_DEVELOPER_ID_P12_PASSWORD` | `.p12` 导出密码 |
| `MACOS_NOTARY_KEY_BASE64` | App Store Connect 团队 API 私钥 `.p8` 的 Base64 |
| `MACOS_NOTARY_KEY_ID` | API Key ID |
| `MACOS_NOTARY_ISSUER_ID` | API Issuer ID |

| Secret | 内容 |
| --- | --- |
| `APPLE_CERTIFICATE_BASE64` | Developer ID Application `.p12` 的 Base64 |
| `APPLE_CERTIFICATE_PASSWORD` | `.p12` 导出密码 |
| `APPLE_ID` | 用于公证的 Apple ID |
| `APPLE_APP_SPECIFIC_PASSWORD` | 该 Apple ID 的 App 专用密码 |
| `APPLE_TEAM_ID` | App Store Connect 团队 ID |

手动运行 CI 会执行常规构建与测试，正式签名和发布由经审批的版本标签触发。

发布任务通过 GitHub CLI 先上传到草稿，全部附件上传成功后公开。上传中断时，先检查该标签是否已有草稿，再按需补齐对应构建的附件和校验文件。[GitHub CLI 发布说明](https://cli.github.com/manual/gh_release_create)
