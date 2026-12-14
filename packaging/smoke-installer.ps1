# This test installs KeyDock Connect in Program Files, exercises Windows DPAPI, and uninstalls it.
# Only run it in a disposable hosted Windows job.
$ErrorActionPreference = 'Stop'
if ($env:RUNNER_ENVIRONMENT -ne 'github-hosted' -or $env:RUNNER_OS -ne 'Windows') {
    throw 'This installation smoke test requires a disposable GitHub-hosted Windows runner.'
}

$evidence = Join-Path (Resolve-Path dist/installer).Path 'smoke-diagnostics.txt'
function Trace-Smoke([string]$message) {
    $line = '{0:u} {1}' -f [datetime]::UtcNow, $message
    Write-Host $line
    Add-Content -Encoding UTF8 -LiteralPath $evidence -Value $line
}
function Invoke-SmokeProcess([string]$label, [string]$file, [string[]]$arguments, [int]$seconds) {
    Trace-Smoke "Starting $label"
    $start = New-Object Diagnostics.ProcessStartInfo
    $start.FileName = $file
    $start.Arguments = [string]::Join(' ', $arguments)
    $start.UseShellExecute = $false
    $p = [Diagnostics.Process]::Start($start)
    if (-not $p.WaitForExit($seconds * 1000)) {
        Trace-Smoke "Timeout in $label (PID $($p.Id))"
        & taskkill.exe /PID $p.Id /T /F | Out-Null
        throw "$label did not exit within $seconds seconds"
    }
    Trace-Smoke "$label exited with $($p.ExitCode)"
    return $p.ExitCode
}
$installDir = Join-Path $env:ProgramFiles 'KeyDock Connect'
if (Test-Path $installDir) { throw 'The install location must be empty on the disposable runner.' }
$installer = (Resolve-Path 'dist/installer/KeyDockConnect-Setup-windows-x64.exe').Path
$version = (Get-Content -Raw -LiteralPath 'VERSION').Trim()
$versionInfo = (Get-Item -LiteralPath $installer).VersionInfo
if ("$($versionInfo.FileMajorPart).$($versionInfo.FileMinorPart).$($versionInfo.FileBuildPart)" -ne $version) {
    throw 'The Windows installer file version differs from VERSION.'
}
$flags = @('/VERYSILENT', '/SUPPRESSMSGBOXES', '/NORESTART')
$continueUninstallFlags = $flags + '/KEYDOCKCONTINUEONRESTOREFAILURE'
$customDir = Join-Path $env:RUNNER_TEMP ('keydock-custom-dir-' + [Guid]::NewGuid().ToString('N'))
$setupCode = Invoke-SmokeProcess 'installation with redirected directory' $installer ($flags + ('/DIR="' + $customDir + '"')) 30
if ($setupCode -ne 7 -or (Test-Path -LiteralPath $installDir) -or (Test-Path -LiteralPath $customDir)) {
    throw 'Setup accepted a directory outside Program Files.'
}

$legacyRegistration = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\{1F72CD21-C12E-40B7-9D93-98527EF65242}_is1'
if (Test-Path -LiteralPath $legacyRegistration) { throw 'The disposable runner already has a legacy install registration.' }
$null = New-Item -Path $legacyRegistration -Force
try {
    $legacyUninstaller = Join-Path $env:RUNNER_TEMP 'missing-legacy-uninstaller.exe'
    $null = New-ItemProperty -LiteralPath $legacyRegistration -Name UninstallString -Value $legacyUninstaller
    $setupCode = Invoke-SmokeProcess 'Program Files installation with broken legacy uninstaller' $installer $flags 90
    if ($setupCode -ne 0 -or (Get-ItemProperty -LiteralPath $legacyRegistration).UninstallString -ne $legacyUninstaller) {
        throw 'Setup did not install with the broken legacy registration intact.'
    }
} finally {
    Remove-Item -LiteralPath $legacyRegistration
}
Trace-Smoke 'Checking installed files against the staged payload'

# Verify installed bytes, including all notices, source archives and routing data.
$stage = (Resolve-Path dist/app).Path
foreach ($file in (Get-ChildItem $stage -Recurse -File)) {
    $relative = $file.FullName.Substring($stage.Length + 1)
    $installed = Join-Path $installDir $relative
    if ((Get-FileHash $installed).Hash -ne (Get-FileHash $file.FullName).Hash) {
        throw "Installed file differs from the verified payload: $relative"
    }
}

$exe = Join-Path $installDir 'KeyDockConnect.exe'
$uninstaller = (Get-Item (Join-Path $installDir 'unins*.exe')).FullName
$testRoot = Join-Path $env:RUNNER_TEMP ('keydock-smoke-' + [Guid]::NewGuid().ToString('N'))
$env:APPDATA = Join-Path $testRoot 'AppData'
$env:CODEX_HOME = Join-Path $testRoot 'codex'
$state = Join-Path $env:APPDATA 'Yungor\KeyDockConnect'
$null = New-Item $state, $env:CODEX_HOME -ItemType Directory -Force
$config = Join-Path $env:CODEX_HOME 'config.toml'
$original = "# synthetic preexisting Codex settings`nmodel = `"previous-model`"`n"
[IO.File]::WriteAllText($config, $original)
$originalHash = (Get-FileHash $config).Hash

# The disposable runner trusts one temporary CA in its machine store. The
# current-user root store can request interactive approval on the desktop.
# All credentials, the SS peer, and the model service are local fixtures. The
# installed application also performs its normal public HTTPS 204 probe.
$fixtureExe = Join-Path $testRoot 'fixture.exe'
Trace-Smoke 'Building synthetic loopback HTTPS fixture'
go build -o $fixtureExe ./packaging/testdata/gateway.go
if ($LASTEXITCODE -ne 0) { throw 'Failed to build local TLS fixture.' }
$listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
$listener.Start()
$ssPort = $listener.LocalEndpoint.Port
$listener.Stop()
$ssConfig = Join-Path $testRoot 'loopback-ss.yaml'
[IO.File]::WriteAllText($ssConfig, @"
mode: direct
log-level: silent
listeners:
  - name: fixture-ss
    type: shadowsocks
    udp: false
    listen: 127.0.0.1
    port: $ssPort
    cipher: 2022-blake3-aes-128-gcm
    password: "AAAAAAAAAAAAAAAAAAAAAA=="
    users: {test-device: "AQEBAQEBAQEBAQEBAQEBAQ=="}
"@)
$fixture = Start-Process $fixtureExe -ArgumentList ('"{0}" {1}' -f $testRoot,$ssPort) -PassThru
$peer = $null
$authority = $null
$process = $null
$exitHandle = $null
$encoding = [Text.Encoding]::UTF8
function Wait-For($description, [scriptblock]$condition, [int]$seconds=20) {
    Trace-Smoke "Waiting for $description"
    $clock = [Diagnostics.Stopwatch]::StartNew()
    while ($clock.Elapsed.TotalSeconds -lt $seconds) {
        $value = & $condition
        if ($value) { Trace-Smoke "Observed $description"; return $value }
        Start-Sleep -Milliseconds 125
    }
    Trace-Smoke "Timed out waiting for $description"
    throw "Timed out waiting for $description"
}
function Get-ProxyActionCount {
    $history = Get-Content -Raw -LiteralPath (Join-Path $state 'diagnostics-history.json') | ConvertFrom-Json
    return @($history | Where-Object { $_.stage -in @('proxy.enable','proxy.disable') }).Count
}
function Open-MoreActions([IntPtr]$window) {
    [KeyDockWindowProbe]::ClickForModal([KeyDockWindowProbe]::Child($window,'button','更多操作'))
    return Wait-For 'native More Actions menu' {
        $popup = [KeyDockWindowProbe]::WindowPopup($window)
        if ($popup -ne [IntPtr]::Zero) { $popup }
    }
}
function Invoke-MoreAction([IntPtr]$window, [string]$label) {
    $popup = Open-MoreActions $window
    [KeyDockWindowProbe]::ChooseMenuItem($popup,$label)
}
function Test-CrossPathTrayIdentity {
    if (-not [KeyDockWindowProbe]::HasGuidTray($initialSink)) {
        throw 'The installed instance must own its tray icon before testing a different executable path.'
    }
    # Separate synthetic state permits a second process from the staged path.
    $info = New-Object Diagnostics.ProcessStartInfo
    $info.FileName = Join-Path $stage 'KeyDockConnect.exe'
    $info.UseShellExecute = $false
    $info.EnvironmentVariables['APPDATA'] = Join-Path $testRoot 'tray-second-appdata'
    $info.EnvironmentVariables['CODEX_HOME'] = Join-Path $testRoot 'tray-second-codex'
    $alternateState = Join-Path ($info.EnvironmentVariables['APPDATA']) 'Yungor\KeyDockConnect'
    $null = New-Item -ItemType Directory -Path $alternateState -Force
    Copy-Item -LiteralPath (Join-Path $state 'device.bin') -Destination $alternateState
    $alternate = [Diagnostics.Process]::Start($info)
    try {
        $alternateWindow = Wait-For 'secondary native window at a different executable path' {
            if ($alternate.HasExited -or [KeyDockWindowProbe]::Window($alternate.Id,'#32770','KeyDock 接入助手') -ne [IntPtr]::Zero) {
                throw 'The secondary instance failed during startup.'
            }
            $h = [KeyDockWindowProbe]::Window($alternate.Id,$null,"KeyDock Connect v$version")
            if ($h -ne [IntPtr]::Zero -and [KeyDockWindowProbe]::IsWindowVisible($h)) { $h }
        }
        $alternateSink = Wait-For 'secondary notification icon registered for its executable path' {
            $h = [KeyDockWindowProbe]::Window($alternate.Id,'WalkNotifyIconSink',$null)
            if ($h -ne [IntPtr]::Zero -and [KeyDockWindowProbe]::HasGuidTray($h)) { $h }
        }
        if ([KeyDockWindowProbe]::TrayGuid($alternateSink) -eq [KeyDockWindowProbe]::TrayGuid($initialSink) -or
            -not [KeyDockWindowProbe]::HasGuidTray($initialSink)) {
            throw 'The two executable paths do not have separate registered tray icons.'
        }
        [KeyDockWindowProbe]::HideViaClose($alternateWindow)
        $null = Wait-For 'hidden secondary window after close' { -not [KeyDockWindowProbe]::IsWindowVisible($alternateWindow) }
        [KeyDockWindowProbe]::SelectTray($alternateSink)
        $null = Wait-For 'secondary window reopened through its tray' { [KeyDockWindowProbe]::IsWindowVisible($alternateWindow) }
        [KeyDockWindowProbe]::SelectMode($alternateWindow,1)
        # The staged process must report its launch location in both places.
        $tunPreflight = '当前运行的程序不在 KeyDock Connect 的标准安装目录。请从托盘退出，再从开始菜单打开。尚未安装时，请到 KeyDock 的「软件下载」下载安装包。'
        $null = Wait-For 'TUN launch location guidance in the proxy card' {
            [KeyDockWindowProbe]::Child($alternateWindow,'label',$tunPreflight) -ne [IntPtr]::Zero
        }
        [KeyDockWindowProbe]::ClickForModal([KeyDockWindowProbe]::Child($alternateWindow,'button','启用 TUN'))
        $tunDialog = Wait-For 'native TUN preflight warning' {
            $h = [KeyDockWindowProbe]::Window($alternate.Id,'#32770','TUN 操作未完成')
            if ($h -ne [IntPtr]::Zero -and [KeyDockWindowProbe]::IsWindowVisible($h)) { $h }
        }
        [KeyDockWindowProbe]::Capture($tunDialog,(Join-Path $shots '07-tun-preflight.png'),'')
        Trace-Smoke ([KeyDockWindowProbe]::AssertDialogMessage($tunDialog,$alternateWindow,$tunPreflight))
        [KeyDockWindowProbe]::HideViaClose($tunDialog)
        $null = Wait-For 'TUN warning dismissed' { -not [KeyDockWindowProbe]::IsWindowVisible($tunDialog) }
        Invoke-MoreAction $alternateWindow '退出接入助手'
        if (-not $alternate.WaitForExit(15000) -or $alternate.ExitCode -ne 0) {
            throw 'The secondary instance failed to exit cleanly.'
        }
    } finally {
        if (-not $alternate.HasExited) { $alternate.Kill(); $null = $alternate.WaitForExit(5000) }
        $alternate.Dispose()
    }
    if ($process.HasExited -or -not [KeyDockWindowProbe]::HasGuidTray($initialSink)) {
        throw 'The secondary instance interrupted the installed instance or its GUID tray.'
    }
}
try {
    $null = Wait-For 'test gateway' { Test-Path (Join-Path $testRoot 'fixture-origin') }
    $origin = Get-Content -Raw (Join-Path $testRoot 'fixture-origin')
    $caPath = Join-Path $testRoot 'test-ca.cer'
    $authority = [Security.Cryptography.X509Certificates.X509Certificate2]::new([string]$caPath)
    $certCode = Invoke-SmokeProcess 'trust disposable HTTPS fixture CA' 'certutil.exe' @('-f','-addstore','Root',('"' + $caPath + '"')) 20
    if ($certCode -ne 0) { throw 'Could not install the disposable fixture CA.' }
    $profile = @{ BaseURL = "$origin/v1"; Key = 'synthetic-ci-helper-key' }
    # Compile against Windows PowerShell's .NET Framework for System.Drawing.
    # Run this smoke in ordinary powershell.exe (set by the workflow).
    Trace-Smoke 'Compiling Win32 window probe'
    Add-Type -Path 'packaging/testdata/NativeWindowProbe.cs' -ReferencedAssemblies @('System.dll','System.Drawing.dll','System.Windows.Forms.dll')
    Trace-Smoke 'Starting installed native application'
    $nativeStderr = Join-Path $testRoot 'native.stderr'
    $process = Start-Process $exe -WorkingDirectory $testRoot -PassThru -RedirectStandardError $nativeStderr
    $exitHandle = [KeyDockWindowProbe]::WatchExit($process.Id)
    Trace-Smoke "Started native PID $($process.Id)"
    $handle = Wait-For 'native Win32 setup window' {
        if ($process.HasExited) { throw 'Application exited before showing its window.' }
        $h = [KeyDockWindowProbe]::Window($process.Id,$null,"KeyDock Connect v$version")
        if ($h -ne [IntPtr]::Zero -and [KeyDockWindowProbe]::IsWindowVisible($h)) { $h }
    }
    $initialSink = [KeyDockWindowProbe]::Window($process.Id,'WalkNotifyIconSink',$null)
    Trace-Smoke ([KeyDockWindowProbe]::DesktopInfo($initialSink))
    $serverField = [KeyDockWindowProbe]::Child($handle,'server','')
    $keyField = [KeyDockWindowProbe]::Child($handle,'key','')
    $shots = (New-Item -ItemType Directory -Force -Path 'dist/installer/screenshots').FullName
    $startButton = Wait-For 'initial action' {
        $h = [KeyDockWindowProbe]::Child($handle,'button','连接并测试')
        if ($h -ne [IntPtr]::Zero) { $h }
    }
    $null = Wait-For 'initial connection status' {
        [KeyDockWindowProbe]::Child($handle,'button','查看详情') -ne [IntPtr]::Zero -and
        [KeyDockWindowProbe]::Child($handle,'label','尚未接入设备') -ne [IntPtr]::Zero -and
        [KeyDockWindowProbe]::Child($handle,'label','系统代理未启用') -ne [IntPtr]::Zero -and
        [KeyDockWindowProbe]::Child($handle,'label-prefix','最近更新时间 ') -eq [IntPtr]::Zero
    }
    if ([KeyDockWindowProbe]::Child($handle,'any-button','打开 Codex') -ne [IntPtr]::Zero) {
        throw 'The native window still contains the Open Codex button.'
    }
    if ([KeyDockWindowProbe]::Child($handle,'label','设备授权') -ne [IntPtr]::Zero -or
        [KeyDockWindowProbe]::Child($handle,'visible-button','重新检查接入') -ne [IntPtr]::Zero -or
        [KeyDockWindowProbe]::Child($handle,'visible-button','查看模型') -ne [IntPtr]::Zero) {
        throw 'Check details or paired-device model controls were visible on first launch.'
    }
    foreach ($tool in @('软件下载','检查更新','打开 Codex 配置文件夹','导出诊断日志','恢复原 Codex 配置','重置 Codex 登录…','退出接入助手')) {
        if ([KeyDockWindowProbe]::Child($handle,'visible-button',$tool) -ne [IntPtr]::Zero) {
            throw "Secondary action remains visible outside of More Actions: $tool"
        }
    }
    [KeyDockWindowProbe]::AssertControlInViewport($handle,[KeyDockWindowProbe]::Child($handle,'button','更多操作'),'底部更多操作')
    [KeyDockWindowProbe]::Capture($handle,(Join-Path $shots '01-first-launch.png'),'设备接入')
    [KeyDockWindowProbe]::AssertControlInViewport($handle,$serverField,'服务器地址')
    [KeyDockWindowProbe]::AssertControlInViewport($handle,$keyField,'设备密钥')
    [KeyDockWindowProbe]::AssertControlInViewport($handle,$startButton,'连接并测试')
    [KeyDockWindowProbe]::Click([KeyDockWindowProbe]::Child($handle,'button','查看详情'))
    $null = Wait-For 'expanded checks with access recheck disabled before enrollment' {
        [KeyDockWindowProbe]::CheckStatus($handle,'设备授权','待检查',$null) -and
        [KeyDockWindowProbe]::Child($handle,'visible-button','重新检查接入') -ne [IntPtr]::Zero -and
        [KeyDockWindowProbe]::Child($handle,'button','重新检查接入') -eq [IntPtr]::Zero
    }
    [KeyDockWindowProbe]::Click([KeyDockWindowProbe]::Child($handle,'button','收起详情'))
    if ([KeyDockWindowProbe]::Child($handle,'label','设备授权') -ne [IntPtr]::Zero) {
        throw 'Connection check details remained visible after collapse.'
    }
    [KeyDockWindowProbe]::SelectTray($initialSink)
    [KeyDockWindowProbe]::Enter($serverField,$origin)
    $moreMenu = Open-MoreActions $handle
    $labels = [KeyDockWindowProbe]::MenuLabels($moreMenu)
    if (($labels -join '|') -cne '软件下载|检查更新||打开 Codex 配置文件夹|导出诊断日志||恢复原 Codex 配置|重置 Codex 登录…||退出接入助手') {
        throw 'More Actions is missing a secondary action or a separator.'
    }
    if ([KeyDockWindowProbe]::IsMenuItemEnabled($moreMenu,6)) {
        throw 'Restore must be disabled before enrollment.'
    }
    if (-not [KeyDockWindowProbe]::IsMenuItemEnabled($moreMenu,7)) {
        throw 'Login reset must be available even without a managed Codex configuration.'
    }
    [KeyDockWindowProbe]::ChooseMenuItem($moreMenu,'检查更新')
    $updateDialog = Wait-For 'update confirmation using the entered server without a Device Key' {
        $h = [KeyDockWindowProbe]::Window($process.Id,$null,'KeyDock Connect 更新')
        if ($h -ne [IntPtr]::Zero -and [KeyDockWindowProbe]::Child($h,'label','发现新版本 v99.0.0') -ne [IntPtr]::Zero) { $h }
    }
    [KeyDockWindowProbe]::Click([KeyDockWindowProbe]::Child($updateDialog,'button','取消'))
    $null = Wait-For 'update cancelled with main window still available' {
        [KeyDockWindowProbe]::Child($handle,'label','已取消更新。') -ne [IntPtr]::Zero
    }
    if (Test-Path (Join-Path $testRoot 'unexpected-update-download')) { throw 'Cancelling an update started a download.' }
    [KeyDockWindowProbe]::Click([KeyDockWindowProbe]::Child($handle,'button','查看详情'))
    [KeyDockWindowProbe]::Enter($keyField,'intentionally-wrong-synthetic-key')
    [KeyDockWindowProbe]::Click($startButton)
    $null = Wait-For 'rejected device credential and enabled retry' {
        $retry = [KeyDockWindowProbe]::Child($handle,'button','连接并测试')
        [KeyDockWindowProbe]::CheckStatus($handle,'设备授权','失败','401') -and $retry -ne [IntPtr]::Zero
    }
    [KeyDockWindowProbe]::Capture($handle,(Join-Path $shots '02-device-key-error.png'),'设备接入')
    $credentialError = [KeyDockWindowProbe]::Child($handle,'label-prefix','服务拒绝了当前密钥（HTTP 401）。请核对服务器地址')
    [KeyDockWindowProbe]::AssertControlInViewport($handle,$credentialError,'设备密钥错误提示')
    $diagnosticsSaveStart = [DateTime]::UtcNow.AddSeconds(-2)
    Invoke-MoreAction $handle '导出诊断日志'
    $saveDialog = Wait-For 'native diagnostics save dialog' {
        $h = [KeyDockWindowProbe]::Window($process.Id,'#32770','导出诊断日志')
        if ($h -ne [IntPtr]::Zero -and [KeyDockWindowProbe]::IsWindowVisible($h)) { $h }
    }
    $expectedName = Wait-For 'default diagnostics filename' { [KeyDockWindowProbe]::DiagnosticFileName($saveDialog) }
    $expectedName = [IO.Path]::ChangeExtension($expectedName, 'txt')
    $savedNotice = '诊断日志已保存到 '
    try {
        Trace-Smoke ([KeyDockWindowProbe]::AcceptFileDialog($handle,$saveDialog))
        $null = Wait-For 'closed diagnostics save dialog' { -not [KeyDockWindowProbe]::IsWindowVisible($saveDialog) }
        $diagnosticsPath = Wait-For 'saved diagnostics path and restored controls' {
            $saved = [KeyDockWindowProbe]::Child($handle,'label-prefix',$savedNotice)
            if ($saved -ne [IntPtr]::Zero -and [KeyDockWindowProbe]::Child($handle,'button','连接并测试') -ne [IntPtr]::Zero) {
                [KeyDockWindowProbe]::Text($saved).Substring($savedNotice.Length)
            }
        }
    } catch {
        Trace-Smoke ([KeyDockWindowProbe]::VisibleDialogs($process.Id))
        $saveFailed = [KeyDockWindowProbe]::Child($handle,'label-prefix','无法保存诊断日志') -ne [IntPtr]::Zero
        Trace-Smoke "Diagnostic export failed in the application=$saveFailed"
        throw
    }
    if (-not [IO.Path]::IsPathRooted($diagnosticsPath)) {
        throw 'The diagnostics notice did not include an absolute path.'
    }
    $actualName = [IO.Path]::GetFileName($diagnosticsPath)
    if ($actualName -ne $expectedName) {
        throw "The diagnostics notice pointed to '$actualName' instead of '$expectedName'."
    }
    if (-not (Test-Path -LiteralPath $diagnosticsPath -PathType Leaf)) {
        throw 'The file from the diagnostics notice was missing.'
    }
    if ((Get-Item -LiteralPath $diagnosticsPath).LastWriteTimeUtc -lt $diagnosticsSaveStart) {
        throw 'The file from the diagnostics notice was older than this export.'
    }
    $diagnostics = Get-Content -Raw -Encoding UTF8 -LiteralPath $diagnosticsPath
    $rejectedAccess = @($diagnostics -split '\r?\n' | Where-Object {
        $_.Contains('[device]') -and $_.Contains('失败') -and $_.Contains('HTTP 401')
    })
    if (-not $diagnostics.StartsWith('KeyDock Connect 诊断报告') -or -not $diagnostics.Contains("应用版本：$version") -or $rejectedAccess.Count -eq 0) {
        throw 'The diagnostic export did not include the rejected device check.'
    }
    if (-not $diagnostics.Contains('当前运行程序：%ProgramFiles%\KeyDock Connect\KeyDockConnect.exe') -or
        -not $diagnostics.Contains('预期核心文件：%ProgramFiles%\KeyDock Connect\core\mihomo.exe（存在）') -or
        $diagnostics -notmatch 'Program Files 本机盘符：[A-Za-z]:' -or
        $diagnostics -notmatch '当前进程管理员权限：(已提升|未提升)') {
        throw 'The diagnosis did not include the installed Windows executable, core and process elevation.'
    }
    if ($diagnostics.Contains('intentionally-wrong-synthetic-key') -or $diagnostics.Contains($origin.Trim())) {
        throw 'The diagnostic export contains the raw device key or gateway origin.'
    }
    $identityLabel = '账号 demo.user · 设备 演示工作站'
    [KeyDockWindowProbe]::Enter($keyField,'fixture-device-key')
    [KeyDockWindowProbe]::Click($startButton)
    $null = Wait-For 'four native connection checks' {
        $ready = [KeyDockWindowProbe]::Child($handle,'button','查看模型')
        [KeyDockWindowProbe]::CheckStatus($handle,'设备授权','完成','演示工作站') -and
        [KeyDockWindowProbe]::CheckStatus($handle,'Codex 配置','完成','synthetic-model') -and
        [KeyDockWindowProbe]::CheckStatus($handle,'模型连通','完成',$null) -and
        [KeyDockWindowProbe]::CheckStatus($handle,'代理连通','跳过','未分配') -and
        [KeyDockWindowProbe]::Child($handle,'label',$identityLabel) -ne [IntPtr]::Zero -and
        [KeyDockWindowProbe]::Child($handle,'label','synthetic-model') -ne [IntPtr]::Zero -and
        $ready -ne [IntPtr]::Zero
    }
    [KeyDockWindowProbe]::Capture($handle,(Join-Path $shots '03-without-subscription.png'),'设备接入')
    [KeyDockWindowProbe]::AssertAlignedChecks($handle)
    if ([KeyDockWindowProbe]::Child($handle,'visible-button','保存模型') -ne [IntPtr]::Zero -or
        [KeyDockWindowProbe]::Child($handle,'visible-button','刷新列表') -ne [IntPtr]::Zero -or
        [KeyDockWindowProbe]::Child($handle,'visible-button','模型检测…') -ne [IntPtr]::Zero) {
        throw 'Model actions were visible without expanding model controls.'
    }
    [KeyDockWindowProbe]::Click([KeyDockWindowProbe]::Child($handle,'button','查看模型'))
    $null = Wait-For 'expanded model controls alongside expanded checks' {
        [KeyDockWindowProbe]::Child($handle,'visible-button','保存模型') -ne [IntPtr]::Zero -and
        [KeyDockWindowProbe]::Child($handle,'visible-button','刷新列表') -ne [IntPtr]::Zero -and
        [KeyDockWindowProbe]::Child($handle,'button','收起详情') -ne [IntPtr]::Zero
    }
    if ([KeyDockWindowProbe]::Child($handle,'visible-button','检测全部') -ne [IntPtr]::Zero -or
        [KeyDockWindowProbe]::HasVisibleModelRows($handle,2)) {
        throw 'The model detection table and actions should live in the popup.'
    }
    [KeyDockWindowProbe]::ClickForModal([KeyDockWindowProbe]::Child($handle,'button','模型检测…'))
    $modelDialog = Wait-For 'native model detection popup' {
        $h = [KeyDockWindowProbe]::Window($process.Id,$null,'模型检测')
        if ($h -ne [IntPtr]::Zero -and [KeyDockWindowProbe]::IsWindowVisible($h)) { $h }
    }
    $checkModels = Wait-For 'two gateway models and enabled batch check' {
        $button = [KeyDockWindowProbe]::Child($modelDialog,'button','检测全部')
        if ($button -ne [IntPtr]::Zero -and [KeyDockWindowProbe]::HasVisibleModelRows($modelDialog,2)) { $button }
    }
    $restrictedProbe = Join-Path $testRoot 'restricted-model-probe'
    if (Test-Path -LiteralPath $restrictedProbe) { throw 'Listing or expanding initiated a model probe.' }
    $configBeforeModelCheck = (Get-FileHash $config).Hash
    $deviceBeforeModelCheck = (Get-FileHash (Join-Path $state 'device.bin')).Hash
    [KeyDockWindowProbe]::Click($checkModels)
    $null = Wait-For 'manual catalog check reaches the rate-limited model and completes' {
        (Test-Path -LiteralPath $restrictedProbe) -and
        [KeyDockWindowProbe]::Child($modelDialog,'label','已完成文本调用检测。') -ne [IntPtr]::Zero -and
        [KeyDockWindowProbe]::Child($modelDialog,'button','检测全部') -ne [IntPtr]::Zero
    }
    # The dialog heading is a standalone label without a padded title row.
    [KeyDockWindowProbe]::Capture($modelDialog,(Join-Path $shots '03-model-detection.png'),'文本调用检测',0)
    $holdModelProbe = Join-Path $testRoot 'hold-restricted-model-probe'
    $null = New-Item -ItemType File -Path $holdModelProbe
    [KeyDockWindowProbe]::Click([KeyDockWindowProbe]::Child($modelDialog,'button','检测全部'))
    $null = Wait-For 'model probe in flight before closing the popup' {
        (Test-Path -LiteralPath (Join-Path $testRoot 'held-model-probe')) -and
        [KeyDockWindowProbe]::Child($modelDialog,'button','停止检测') -ne [IntPtr]::Zero
    }
    [KeyDockWindowProbe]::Click([KeyDockWindowProbe]::Child($modelDialog,'button','关闭'))
    $null = Wait-For 'closing the popup cancels the in-flight gateway request' {
        -not [KeyDockWindowProbe]::IsWindowVisible($modelDialog) -and
        (Test-Path -LiteralPath (Join-Path $testRoot 'canceled-model-probe')) -and
        [KeyDockWindowProbe]::Child($handle,'button','模型检测…') -ne [IntPtr]::Zero
    }
    Remove-Item -LiteralPath $holdModelProbe
    if ((Get-FileHash $config).Hash -ne $configBeforeModelCheck -or
        (Get-FileHash (Join-Path $state 'device.bin')).Hash -ne $deviceBeforeModelCheck) {
        throw 'Checking the model catalog changed the saved device or Codex settings.'
    }
    [KeyDockWindowProbe]::Click([KeyDockWindowProbe]::Child($handle,'button','收起模型'))
    if ([KeyDockWindowProbe]::Child($handle,'visible-button','保存模型') -ne [IntPtr]::Zero -or
        [KeyDockWindowProbe]::HasVisibleModelRows($handle,2)) {
        throw 'Model actions remained visible after collapse.'
    }
    $beforeRestore = (Get-FileHash $config).Hash
    Invoke-MoreAction $handle '恢复原 Codex 配置'
    $restoreDialog = Wait-For 'restore confirmation after enrollment' {
        $h = [KeyDockWindowProbe]::Window($process.Id,'#32770','恢复原 Codex 配置')
        if ($h -ne [IntPtr]::Zero -and [KeyDockWindowProbe]::IsWindowVisible($h)) { $h }
    }
    [KeyDockWindowProbe]::HideViaClose($restoreDialog)
    $null = Wait-For 'restore cancelled' { -not [KeyDockWindowProbe]::IsWindowVisible($restoreDialog) }
    if ((Get-FileHash $config).Hash -ne $beforeRestore) { throw 'Cancelling restore changed the Codex configuration.' }

    # A login reset is a separate action. Close the warning without approving it.
    $fixtureAuth = Join-Path $env:CODEX_HOME 'auth.json'
    if (Test-Path -LiteralPath $fixtureAuth) { throw 'Unexpected login file in the disposable Codex home.' }
    [IO.File]::WriteAllText($fixtureAuth, '{"OPENAI_API_KEY":"synthetic-cancel-test"}')
    $authBeforeReset = (Get-FileHash -LiteralPath $fixtureAuth).Hash
    $deviceBeforeReset = (Get-FileHash -LiteralPath (Join-Path $state 'device.bin')).Hash
    Invoke-MoreAction $handle '重置 Codex 登录…'
    $resetDialog = Wait-For 'Codex login reset warning' {
        $h = [KeyDockWindowProbe]::Window($process.Id,'#32770','重置 Codex 登录')
        if ($h -ne [IntPtr]::Zero -and [KeyDockWindowProbe]::IsWindowVisible($h)) { $h }
    }
    $warning = Wait-For 'Codex login reset warning text' {
        $label = [KeyDockWindowProbe]::Child($resetDialog,'label-prefix','请先完全退出 Codex')
        if ($label -ne [IntPtr]::Zero) { [KeyDockWindowProbe]::Text($label) }
    }
    if (-not $warning.Contains($env:CODEX_HOME) -or -not $warning.Contains('API Key') -or -not $warning.Contains('登录凭据不备份')) {
        throw 'The reset warning omits the affected Codex home or login impact.'
    }
    [KeyDockWindowProbe]::HideViaClose($resetDialog)
    $null = Wait-For 'Codex login reset cancelled without clearing access results' {
        [KeyDockWindowProbe]::Child($handle,'label','已取消重置 Codex 登录。') -ne [IntPtr]::Zero -and
        [KeyDockWindowProbe]::CheckStatus($handle,'Codex 配置','完成','synthetic-model') -and
        [KeyDockWindowProbe]::CheckStatus($handle,'模型连通','完成',$null)
    }
    if ((Get-FileHash -LiteralPath $config).Hash -ne $beforeRestore -or
        (Get-FileHash -LiteralPath $fixtureAuth).Hash -ne $authBeforeReset -or
        (Get-FileHash -LiteralPath (Join-Path $state 'device.bin')).Hash -ne $deviceBeforeReset) {
        throw 'Cancelling login reset changed the Codex configuration, login or device enrollment.'
    }
    Remove-Item -LiteralPath $fixtureAuth

    # Rechecking access uses the paired device even with unsaved form edits.
    $configBeforeRecheck = (Get-FileHash $config).Hash
    $deviceFile = Join-Path $state 'device.bin'
    $enrollmentBeforeRecheck = (Get-FileHash $deviceFile).Hash
    $pendingServer = "$origin/not-applied"
    [KeyDockWindowProbe]::Enter($serverField,$pendingServer)
    [KeyDockWindowProbe]::Click([KeyDockWindowProbe]::Child($handle,'button','重新检查接入'))
    $null = Wait-For 'independent access recheck using the saved device' {
        [KeyDockWindowProbe]::Child($handle,'label','设备接入检查已完成。') -ne [IntPtr]::Zero -and
        [KeyDockWindowProbe]::CheckStatus($handle,'设备授权','完成','演示工作站') -and
        [KeyDockWindowProbe]::CheckStatus($handle,'Codex 配置','完成','synthetic-model') -and
        [KeyDockWindowProbe]::CheckStatus($handle,'模型连通','完成',$null) -and
        [KeyDockWindowProbe]::CheckStatus($handle,'代理连通','跳过',$null)
    }
    if ([KeyDockWindowProbe]::Text($serverField) -ne $pendingServer -or
        (Get-FileHash $config).Hash -ne $configBeforeRecheck -or (Get-FileHash $deviceFile).Hash -ne $enrollmentBeforeRecheck) {
        throw 'Access recheck changed the form, Codex configuration, or saved enrollment.'
    }
    $revoked = New-Item -ItemType File -Path (Join-Path $testRoot 'device-revoked')
    try {
        [KeyDockWindowProbe]::Click([KeyDockWindowProbe]::Child($handle,'button','重新检查接入'))
        $null = Wait-For 'revoked access clears previous downstream results and enables retry' {
            [KeyDockWindowProbe]::Child($handle,'button','重新检查接入') -ne [IntPtr]::Zero -and
            [KeyDockWindowProbe]::CheckStatus($handle,'设备授权','失败','401') -and
            [KeyDockWindowProbe]::CheckStatus($handle,'Codex 配置','跳过','设备授权未通过') -and
            [KeyDockWindowProbe]::CheckStatus($handle,'模型连通','跳过','设备授权未通过') -and
            [KeyDockWindowProbe]::CheckStatus($handle,'代理连通','跳过','设备授权未通过')
        }
    } finally {
        Remove-Item -LiteralPath $revoked.FullName
        [KeyDockWindowProbe]::Enter($serverField,$origin)
    }

    # Give the same paired device a loopback SS2022 node. Resync with the
    # saved Device Key and simulate clock drift without changing Windows time.
    $null = New-Item -ItemType File -Path (Join-Path $testRoot 'subscription-enabled')
    $skewMarker = Join-Path $testRoot 'proxy-clock-skew-failure'
    $null = New-Item -ItemType File -Path $skewMarker
    $clockHint = '检测到本机时钟比 KeyDock 服务端慢了 30 秒以上。请在 Windows 时间设置中点「立即同步」，再复测。'
    $tunHint = '若 Clash 等其他代理工具开启了 TUN（虚拟网卡），可在对应工具中关闭 TUN，再点「重新检查接入」。'
    try {
        [KeyDockWindowProbe]::Click($startButton)
        $null = Wait-For 'visible clock and TUN guidance after a proxy failure' {
            $timeSettings = [KeyDockWindowProbe]::Child($handle,'button','打开时间设置')
            [KeyDockWindowProbe]::CheckStatus($handle,'设备授权','完成','演示工作站') -and
            [KeyDockWindowProbe]::CheckStatus($handle,'Codex 配置','完成','synthetic-model') -and
            [KeyDockWindowProbe]::CheckStatus($handle,'模型连通','完成',$null) -and
            [KeyDockWindowProbe]::CheckStatus($handle,'代理连通','失败','HTTP 503') -and
            [KeyDockWindowProbe]::Child($handle,'label','代理故障排查') -ne [IntPtr]::Zero -and
            [KeyDockWindowProbe]::Child($handle,'label',$clockHint) -ne [IntPtr]::Zero -and
            [KeyDockWindowProbe]::Child($handle,'label',$tunHint) -ne [IntPtr]::Zero -and
            [KeyDockWindowProbe]::IsWindowVisible($timeSettings)
        }
        [KeyDockWindowProbe]::Capture($handle,(Join-Path $shots '06-proxy-troubleshooting.png'),'设备接入')
    } finally {
        Remove-Item -LiteralPath $skewMarker
    }

    # Restore the normal subscription and exercise the system-proxy actions.
    # Keep the synthetic SS peer outside the installation tree during upgrades.
    $peer = Start-Process (Join-Path $stage 'core\mihomo.exe') -ArgumentList ('-d "{0}" -f "{1}"' -f $testRoot,$ssConfig) -PassThru
    $null = Wait-For 'local SS2022 fixture listener' {
        if ($peer.HasExited) { throw 'Loopback SS peer exited early.' }
        $client = [Net.Sockets.TcpClient]::new()
        try { $client.Connect('127.0.0.1',$ssPort); $true } catch { $false } finally { $client.Dispose() }
    }
    [KeyDockWindowProbe]::Click($startButton)
    $null = Wait-For 'assigned SS subscription tested without enabling Windows proxy' {
        $canEnable = [KeyDockWindowProbe]::Child($handle,'button','启用系统代理')
        $off = [KeyDockWindowProbe]::Child($handle,'label','系统代理未启用')
        $done = [KeyDockWindowProbe]::CheckStatus($handle,'代理连通','完成',$null)
        $offline = [KeyDockWindowProbe]::CheckStatus($handle,'代理连通','失败',$null)
        ($done -or $offline) -and $canEnable -ne [IntPtr]::Zero -and $off -ne [IntPtr]::Zero -and
        [KeyDockWindowProbe]::Child($handle,'label',$clockHint) -eq [IntPtr]::Zero -and
        [KeyDockWindowProbe]::Child($handle,'label','最近更新时间 尚未更新') -ne [IntPtr]::Zero
    } 55
    Trace-Smoke ("Public 204 probe through local SS peer succeeded: " + [KeyDockWindowProbe]::CheckStatus($handle,'代理连通','完成',$null))
    $managed = [IO.File]::ReadAllBytes($config)
    $managedHash = (Get-FileHash $config).Hash
    if ($encoding.GetString($managed).Contains($profile.Key)) { throw 'The Codex profile contains a plaintext key.' }
    $shot = Join-Path (Resolve-Path dist/installer).Path 'KeyDockConnect-window.png'
    $connectedShot = Join-Path $shots '03-connected.png'
    [KeyDockWindowProbe]::Capture($handle,$connectedShot,'设备接入')
    [KeyDockWindowProbe]::AssertReadableLabel($handle,$identityLabel)
    [KeyDockWindowProbe]::AssertReadableLabel($handle,'synthetic-model')
    [KeyDockWindowProbe]::AssertReadableLabel($handle,'启用后，使用系统代理的应用流量将按订阅规则分流。')
    Copy-Item $connectedShot $shot -Force
    Test-CrossPathTrayIdentity

    $internetSettings = 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Internet Settings'
    $beforeSelection = Get-ItemProperty $internetSettings
    $actionsBeforeSelection = Get-ProxyActionCount
    [KeyDockWindowProbe]::SelectMode($handle,1)
    $null = Wait-For 'TUN selected and awaiting confirmation' {
        [KeyDockWindowProbe]::Child($handle,'button','启用 TUN') -ne [IntPtr]::Zero -and
        [KeyDockWindowProbe]::Child($handle,'label','TUN 未启用') -ne [IntPtr]::Zero -and
        [KeyDockWindowProbe]::Child($handle,'label','通过虚拟网卡按订阅规则分流，覆盖绕过系统代理的应用。') -ne [IntPtr]::Zero
    }
    [KeyDockWindowProbe]::SelectMode($handle,0)
    $null = Wait-For 'system proxy selected and awaiting confirmation' {
        [KeyDockWindowProbe]::Child($handle,'button','启用系统代理') -ne [IntPtr]::Zero -and
        [KeyDockWindowProbe]::Child($handle,'label','系统代理未启用') -ne [IntPtr]::Zero
    }
    $afterSelection = Get-ItemProperty $internetSettings
    if ($afterSelection.ProxyEnable -ne $beforeSelection.ProxyEnable -or $afterSelection.ProxyServer -ne $beforeSelection.ProxyServer -or (Get-ProxyActionCount) -ne $actionsBeforeSelection) {
        throw 'Changing the selection attempted to update the Windows proxy without confirmation.'
    }
    [KeyDockWindowProbe]::Click([KeyDockWindowProbe]::Child($handle,'button','启用系统代理'))
    $null = Wait-For 'enabled Windows proxy and matching UI state' {
        $button = [KeyDockWindowProbe]::Child($handle,'button','关闭系统代理')
        if ($button -ne [IntPtr]::Zero -and [KeyDockWindowProbe]::Child($handle,'label','系统代理已启用') -ne [IntPtr]::Zero) { $button }
    }
    $updatedAt = [KeyDockWindowProbe]::Text([KeyDockWindowProbe]::Child($handle,'label-prefix','最近更新时间 '))
    if ($updatedAt -notmatch '^最近更新时间 \d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$') {
        throw 'The proxy card does not display a full subscription update timestamp.'
    }
    [KeyDockWindowProbe]::AssertReadableLabel($handle,$updatedAt)
    $inet = Get-ItemProperty $internetSettings
    if ($inet.ProxyEnable -ne 1 -or $inet.ProxyServer -notmatch '^127\.0\.0\.1:[0-9]+$') { throw 'UI proxy status does not match Windows Internet Settings.' }
    $actionsBeforeSelection = Get-ProxyActionCount
    [KeyDockWindowProbe]::SelectMode($handle,1)
    $null = Wait-For 'active system proxy awaiting confirmation to switch to TUN' {
        [KeyDockWindowProbe]::Child($handle,'button','切换至 TUN') -ne [IntPtr]::Zero -and
        [KeyDockWindowProbe]::Child($handle,'label','系统代理已启用') -ne [IntPtr]::Zero
    }
    $pending = Get-ItemProperty $internetSettings
    if ($pending.ProxyEnable -ne $inet.ProxyEnable -or $pending.ProxyServer -ne $inet.ProxyServer -or (Get-ProxyActionCount) -ne $actionsBeforeSelection) {
        throw 'Selecting TUN interrupted the active Windows system proxy.'
    }
    [KeyDockWindowProbe]::SelectMode($handle,0)
    $turnOff = Wait-For 'system proxy selected again' {
        $button = [KeyDockWindowProbe]::Child($handle,'button','关闭系统代理')
        if ($button -ne [IntPtr]::Zero) { $button }
    }
    # The ephemeral fixture CA has no revocation service. Schannel still
    # validates the certificate chain and host and rejects revoked certificates.
    $throughSS = & "$env:SystemRoot\System32\curl.exe" -fsS --ssl-revoke-best-effort --max-time 8 --noproxy unused.invalid --proxy "http://$($inet.ProxyServer)" "$origin/check-proxy"
    if ($LASTEXITCODE -ne 0 -or $throughSS -ne 'KeyDock fixture reached') { throw 'The enabled system proxy did not relay the local TLS fixture over SS2022.' }
    [KeyDockWindowProbe]::Capture($handle,(Join-Path $shots '05-proxy-enabled.png'),'设备接入')
    [KeyDockWindowProbe]::Click($turnOff)
    $null = Wait-For 'disabled system proxy' {
        [KeyDockWindowProbe]::Child($handle,'button','启用系统代理') -ne [IntPtr]::Zero -and
        [KeyDockWindowProbe]::Child($handle,'label','系统代理未启用') -ne [IntPtr]::Zero -and
        [KeyDockWindowProbe]::Child($handle,'label',$updatedAt) -ne [IntPtr]::Zero
    }
    Trace-Smoke 'Checking installed DPAPI credential helper and MCP stdio server'
    $managedText = $encoding.GetString($managed)
    if (-not $managedText.Contains('[mcp_servers.keydock-connect]') -or $managedText.Contains('developer_instructions')) {
        throw 'Managed Codex config missed MCP registration or injected developer_instructions.'
    }
    $info = New-Object Diagnostics.ProcessStartInfo
    $info.FileName = $exe
    $info.Arguments = '--credential'
    $info.UseShellExecute = $false
    $info.RedirectStandardOutput = $true
    $helper = [Diagnostics.Process]::Start($info)
    if (-not $helper.WaitForExit(8000)) { $helper.Kill(); throw 'Credential helper did not exit' }
    if ($helper.ExitCode -ne 0 -or $helper.StandardOutput.ReadToEnd().Trim() -cne $profile.Key) { throw 'Installed credential helper failed.' }
    $helper.Dispose()

    $mcpInfo = New-Object Diagnostics.ProcessStartInfo
    $mcpInfo.FileName = $exe
    $mcpInfo.Arguments = '--mcp'
    $mcpInfo.UseShellExecute = $false
    $mcpInfo.RedirectStandardInput = $true
    $mcpInfo.RedirectStandardOutput = $true
    $mcp = [Diagnostics.Process]::Start($mcpInfo)
    $mcp.StandardInput.WriteLine('{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}')
    $mcp.StandardInput.WriteLine('{"jsonrpc":"2.0","id":2,"method":"tools/list"}')
    $mcp.StandardInput.Close()
    if (-not $mcp.WaitForExit(8000)) { $mcp.Kill(); throw 'Installed MCP server did not exit on EOF' }
    $mcpOut = $mcp.StandardOutput.ReadToEnd()
    if ($mcp.ExitCode -ne 0 -or -not $mcpOut.Contains('"generate_image"') -or -not $mcpOut.Contains('"edit_image"')) {
        throw 'Installed MCP server failed handshake or tools/list.'
    }
    $mcp.Dispose()

    $runningAttempt = Invoke-SmokeProcess 'uninstall while app is open with recovery override' $uninstaller $continueUninstallFlags 35
    if ($runningAttempt -eq 0 -or -not (Test-Path $exe)) { throw 'Uninstall must stop while KeyDock Connect is running.' }
    $updateFlags = $flags + ('/KEYDOCKUPDATEPID=' + $process.Id)
    $updateWhileRunning = Invoke-SmokeProcess 'online installer while app is open' $installer $updateFlags 35
    if ($updateWhileRunning -ne 7 -or $process.HasExited -or (Get-FileHash $config).Hash -ne $managedHash) {
        throw 'Online installer did not preserve the running app and its Codex configuration.'
    }
    [KeyDockWindowProbe]::HideViaClose($handle)
    $null = Wait-For 'hidden native window' { -not [KeyDockWindowProbe]::IsWindowVisible($handle) }
    if ($process.HasExited) { throw "Primary exited after hide (exit $($process.ExitCode))" }
    Trace-Smoke 'Testing second launch'
    $second = Start-Process $exe -PassThru
    if (-not $second.WaitForExit(12000)) { $second.Kill(); throw 'Second launch timed out' }
    if ($second.ExitCode -ne 0) { throw 'Second launch failed to signal the primary window.' }
    $null = Wait-For 'same primary HWND reopened by second launch' { [KeyDockWindowProbe]::IsWindowVisible($handle) }
    [KeyDockWindowProbe]::HideViaClose($handle)
    $null = Wait-For 'hidden native window before tray activation' { -not [KeyDockWindowProbe]::IsWindowVisible($handle) }
    $sink = [KeyDockWindowProbe]::Window($process.Id,'WalkNotifyIconSink',$null)
    # Exercise the pinned Walk version's real Shell_NotifyIcon callback and its menu.
    [KeyDockWindowProbe]::SelectTray($sink)
    $null = Wait-For 'visible native window after notification-area selection' { [KeyDockWindowProbe]::IsWindowVisible($handle) }
    Trace-Smoke ([KeyDockWindowProbe]::DesktopInfo($sink))
    $physical = [KeyDockWindowProbe]::RightClickTrayIcon($sink)
    Trace-Smoke "Shell icon accepted a physical right click: $physical"
    if ($physical) { Start-Sleep -Milliseconds 400 }
    if ([KeyDockWindowProbe]::TrayPopup($sink) -eq [IntPtr]::Zero) {
        [KeyDockWindowProbe]::OpenTrayMenu($sink)
    }
    Start-Sleep -Milliseconds 250
    Trace-Smoke ([KeyDockWindowProbe]::DesktopInfo($sink))
    $popup = Wait-For 'tray context menu' {
        $h = [KeyDockWindowProbe]::TrayPopup($sink)
        if ($h -ne [IntPtr]::Zero -and [KeyDockWindowProbe]::IsWindowVisible($h)) { $h }
    }
    if ([KeyDockWindowProbe]::MenuLabel($popup,0) -ne '打开 KeyDock Connect' -or [KeyDockWindowProbe]::MenuLabel($popup,1) -ne '退出接入助手') {
        throw 'The notification-area menu is missing its open or exit action.'
    }
    [KeyDockWindowProbe]::CaptureTray($popup,$sink,(Join-Path $shots '04-tray-menu.png'))
    [KeyDockWindowProbe]::ExitViaMenu($popup)
    if (-not $process.WaitForExit(15000)) { throw 'The installed application did not exit through its notification-area menu.' }
    $exitCode = [KeyDockWindowProbe]::ExitStatus($exitHandle)
    Trace-Smoke "Installed application exited through the tray with code $exitCode"
    if ($exitCode -ne 0) { throw "Tray exit failed (exit $exitCode)" }

    # A user edit can prevent restoration but must never prevent an in-place update.
    $externalEdit = $encoding.GetString($managed).Replace($profile.BaseURL, 'https://other.example.invalid/v1')
    if ($externalEdit -ceq $encoding.GetString($managed)) { throw 'No managed base URL to edit.' }
    [IO.File]::WriteAllText($config, $externalEdit)
    $modifiedHash = (Get-FileHash $config).Hash
    $deviceFile = Join-Path $state 'device.bin'
    $deviceHash = (Get-FileHash $deviceFile).Hash
    $restoreFile = Join-Path $state 'codex-state.bin'
    $restoreHash = (Get-FileHash $restoreFile).Hash
    $setupLog = Join-Path $testRoot 'online-update-setup.log'
    $updateAfterExit = Invoke-SmokeProcess 'online installer after app exit' $installer ($updateFlags + ('/LOG="' + $setupLog + '"')) 45
    if ($updateAfterExit -ne 0 -or -not (Test-Path $exe) -or (Get-FileHash $config).Hash -ne $modifiedHash -or
        (Get-FileHash $deviceFile).Hash -ne $deviceHash -or (Get-FileHash $restoreFile).Hash -ne $restoreHash) {
        if (Test-Path -LiteralPath $setupLog) { Get-Content -LiteralPath $setupLog -Tail 40 }
        throw 'Online installer did not preserve the Codex edit, recovery state and device enrollment.'
    }

    $conflict = Invoke-SmokeProcess 'uninstall with a conflicting edit' $uninstaller $flags 35
    if ($conflict -eq 0 -or -not (Test-Path $exe) -or (Get-FileHash $config).Hash -ne $modifiedHash) {
        throw 'Unattended uninstall without consent did not preserve the conflicting Codex configuration and helper.'
    }
    $conflict = Invoke-SmokeProcess 'uninstall with a conflicting edit and recovery override' $uninstaller $continueUninstallFlags 35
    if ($conflict -ne 0 -or (Test-Path $exe) -or (Get-FileHash $config).Hash -ne $modifiedHash -or
        (Get-FileHash $deviceFile).Hash -ne $deviceHash -or (Get-FileHash $restoreFile).Hash -ne $restoreHash) {
        throw 'Continuing uninstall did not remove the app while preserving the Codex edit, recovery state and device enrollment.'
    }
    # Inno's temporary process deletes the original uninstaller after it returns its exit code.
    $null = Wait-For 'uninstaller removed after conflicting edit test' { -not (Test-Path -LiteralPath $uninstaller) }

    $setupCode = Invoke-SmokeProcess 'reinstall for missing executable test' $installer $flags 90
    if ($setupCode -ne 0) { throw "Reinstall failed ($setupCode)." }
    $uninstaller = (Get-Item (Join-Path $installDir 'unins*.exe')).FullName
    $registration = 'HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\{1F72CD21-C12E-40B7-9D93-98527EF65242}_is1'
    if (-not (Test-Path -LiteralPath $registration)) { throw 'Missing uninstall registration after reinstall.' }
    Remove-Item -LiteralPath $exe
    $missingExe = Invoke-SmokeProcess 'uninstall with no executable and recovery override' $uninstaller $continueUninstallFlags 35
    if ($missingExe -ne 0 -or (Test-Path -LiteralPath $registration) -or (Get-FileHash $config).Hash -ne $modifiedHash) {
        throw 'Continuing uninstall with no executable did not remove the installation and preserve the Codex edit.'
    }
    $null = Wait-For 'uninstaller removed after missing executable test' { -not (Test-Path -LiteralPath $uninstaller) }

    $setupCode = Invoke-SmokeProcess 'reinstall for clean uninstall test' $installer $flags 90
    if ($setupCode -ne 0) { throw "Reinstall failed ($setupCode)." }
    $uninstaller = (Get-Item (Join-Path $installDir 'unins*.exe')).FullName
    [IO.File]::WriteAllBytes($config, $managed)
    $uninstall = Invoke-SmokeProcess 'clean uninstall' $uninstaller $flags 45
    if ($uninstall -ne 0 -or (Test-Path $exe) -or (Test-Path $deviceFile) -or (Get-FileHash $config).Hash -ne $originalHash) {
        throw 'Uninstall did not remove the program and restore the original Codex configuration.'
    }
    Write-Host 'Verified native Windows setup, update, enrollment, model probe, credential helper, tray actions and uninstall with or without configuration recovery.'
} catch {
    Trace-Smoke ('Failure: ' + $_.Exception.Message)
    if ($null -ne $process) {
        $process.Refresh()
        if ($process.HasExited -and $null -ne $exitHandle) { Trace-Smoke "Native PID $($process.Id) exited with $([KeyDockWindowProbe]::ExitStatus($exitHandle))" }
        else { Trace-Smoke "Native PID $($process.Id), main HWND $($process.MainWindowHandle)" }
    }
    throw
} finally {
    if ($null -ne $process -and -not $process.HasExited) { $process.Kill(); $null = $process.WaitForExit(5000) }
    if (Test-Path (Join-Path $state 'system-proxy.dpapi')) {
        $null = Invoke-SmokeProcess 'restore fixture Windows proxy' $exe @('--prepare-uninstall') 30
    }
    if ($null -ne $peer -and -not $peer.HasExited) { $peer.Kill(); $null = $peer.WaitForExit(5000) }
    if ($null -ne $exitHandle) { $exitHandle.Dispose() }
    if ($nativeStderr -and (Test-Path -LiteralPath $nativeStderr)) {
        $crash = [IO.File]::ReadAllText($nativeStderr)
        foreach ($sensitive in @('fixture-device-key','intentionally-wrong-synthetic-key','synthetic-ci-helper-key')) {
            $crash = $crash.Replace($sensitive,'[REDACTED]')
        }
        if ($crash) { Add-Content -Encoding UTF8 -LiteralPath $evidence -Value ("Native stderr:`n" + $crash) }
    }
    if (-not $fixture.HasExited) { $fixture.Kill(); $null = $fixture.WaitForExit(5000) }
    if ($null -ne $authority) {
        $path = 'Cert:\LocalMachine\Root\' + $authority.Thumbprint
        if (Test-Path -LiteralPath $path) {
            $removeCode = Invoke-SmokeProcess 'remove disposable HTTPS fixture CA' 'certutil.exe' @('-delstore','Root',$authority.Thumbprint) 15
            if ($removeCode -ne 0) { throw 'Could not remove the disposable fixture CA' }
        }
        $authority.Dispose()
    }
}
