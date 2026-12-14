#define AppName "KeyDock Connect Uninstall QA"
#define AppExe "KeyDockConnect.exe"
#define AppGuid "20312BCE-04D6-422B-BCEE-569A6B50A18B"
#define InstallDir "{commonpf64}\KeyDock Connect Uninstall QA"
#ifndef AppVersion
  #error "Run packaging/build-installer.ps1 to supply the release version."
#endif

[Setup]
AppId={{{#AppGuid}}
AppName={#AppName}
AppVersion={#AppVersion}
VersionInfoVersion={#AppVersion}
AppPublisher=Yungor
PrivilegesRequired=admin
ArchitecturesAllowed=x64os
ArchitecturesInstallIn64BitMode=x64os
DefaultDirName={#InstallDir}
UsePreviousAppDir=no
DisableDirPage=yes
DisableProgramGroupPage=yes
UninstallDisplayIcon={app}\{#AppExe}
OutputDir=..\dist\installer
OutputBaseFilename=KeyDockConnect-Setup-windows-x64
Compression=lzma2
SolidCompression=yes
WizardStyle=modern
CloseApplications=no

[Languages]
Name: "zh"; MessagesFile: "..\dist\inno-language\ChineseSimplified.isl"
Name: "en"; MessagesFile: "compiler:Default.isl"

[Tasks]
Name: "desktopicon"; Description: "{cm:CreateDesktopIcon}"; GroupDescription: "{cm:AdditionalIcons}"; Flags: unchecked

[Files]
Source: "..\dist\app\*"; DestDir: "{app}"; Flags: ignoreversion recursesubdirs createallsubdirs

[Icons]
Name: "{commonprograms}\{#AppName}"; Filename: "{app}\{#AppExe}"
Name: "{commondesktop}\{#AppName}"; Filename: "{app}\{#AppExe}"; Tasks: desktopicon

[Code]
const
  UpdatePIDOption = '/KEYDOCKUPDATEPID=';
  SynchronizeProcess = $00100000;
  WaitObject0 = 0;
  ErrorInvalidParameter = 87;
  AppRunningExitCode = 2; // uninstallAppRunningExitCode in the application
  ContinueOnRestoreFailureOption = '/KEYDOCKCONTINUEONRESTOREFAILURE';

var
  LegacyInstallDetected: Boolean;

function OpenProcess(DesiredAccess: DWORD; InheritHandle: BOOL; ProcessID: DWORD): THandle;
  external 'OpenProcess@kernel32.dll stdcall';
function WaitForSingleObject(Handle: THandle; Milliseconds: DWORD): DWORD;
  external 'WaitForSingleObject@kernel32.dll stdcall';
function CloseHandle(Handle: THandle): BOOL;
  external 'CloseHandle@kernel32.dll stdcall';

function UpdateParentPID: Integer;
var
  Index: Integer;
  Argument: String;
begin
  Result := 0;
  for Index := 1 to ParamCount do begin
    Argument := ParamStr(Index);
    if Pos(UpdatePIDOption, Uppercase(Argument)) = 1 then begin
      Result := StrToIntDef(Copy(Argument, Length(UpdatePIDOption) + 1, Length(Argument)), -1);
      Exit;
    end;
  end;
end;

function WaitForUpdatingApp: Boolean;
var
  ProcessID: Integer;
  ProcessHandle: THandle;
begin
  ProcessID := UpdateParentPID;
  Result := ProcessID = 0;
  if ProcessID <= 0 then
    Exit;
  ProcessHandle := OpenProcess(SynchronizeProcess, False, ProcessID);
  if ProcessHandle = 0 then begin
    // Windows reports an invalid process ID when the app has already exited.
    Result := DLLGetLastError = ErrorInvalidParameter;
  end else begin
    Result := WaitForSingleObject(ProcessHandle, 20000) = WaitObject0;
    CloseHandle(ProcessHandle);
  end;
end;

function PrepareToInstall(var NeedsRestart: Boolean): String;
var
  ExitCode: Integer;
begin
  Result := '';
  if CompareText(RemoveBackslashUnlessRoot(WizardDirValue), ExpandConstant('{#InstallDir}')) <> 0 then begin
    Result := CustomMessage('FixedInstallDir');
    Exit;
  end;
  if not WaitForUpdatingApp then begin
    Result := CustomMessage('UpdateAppRunning');
    Exit;
  end;
  // A stale per-user registration should still allow installation in Program Files.
  try
    LegacyInstallDetected := ExecAsOriginalUser(ExpandConstant('{sys}\reg.exe'),
      'query "HKCU\Software\Microsoft\Windows\CurrentVersion\Uninstall\{{#AppGuid}}_is1"',
      ExpandConstant('{sys}'), SW_HIDE, ewWaitUntilTerminated, ExitCode) and (ExitCode = 0);
  except
    Log('Could not check the original user''s legacy install registration.');
  end;
end;

procedure CurStepChanged(CurStep: TSetupStep);
begin
  if CurStep <> ssDone then
    Exit;
  if LegacyInstallDetected then
    SuppressibleMsgBox(FmtMessage(CustomMessage('LegacyInstallComplete'), [ExpandConstant('{app}\{#AppExe}')]),
      mbInformation, MB_OK, IDOK)
  else if UpdateParentPID > 0 then
    SuppressibleMsgBox(CustomMessage('OnlineUpdateComplete'), mbInformation, MB_OK, IDOK);
end;

function ContinueOnRestoreFailure: Boolean;
var
  Index: Integer;
begin
  for Index := 1 to ParamCount do begin
    if CompareText(ParamStr(Index), ContinueOnRestoreFailureOption) = 0 then begin
      Result := True;
      Exit;
    end;
  end;
  Result := SuppressibleMsgBox(CustomMessage('ContinueUninstall'), mbConfirmation,
    MB_YESNO or MB_DEFBUTTON2, IDNO) = IDYES;
end;

// Run after the user confirms uninstall and before Inno removes any files.
procedure CurUninstallStepChanged(CurUninstallStep: TUninstallStep);
var
  ExitCode: Integer;
  Ready: Boolean;
begin
  if CurUninstallStep = usUninstall then begin
    CreateMutex('Local\Yungor.KeyDockConnect.UninstallQA.Uninstalling');
    Ready := Exec(ExpandConstant('{app}\{#AppExe}'), '--prepare-uninstall',
      ExpandConstant('{app}'), SW_HIDE, ewWaitUntilTerminated, ExitCode);
    if Ready and (ExitCode = AppRunningExitCode) then begin
      SuppressibleMsgBox(CustomMessage('UninstallAppRunning'), mbError, MB_OK, IDOK);
      Abort;
    end;
    if (not Ready) or (ExitCode <> 0) then begin
      Log('KeyDock Connect could not complete configuration recovery.');
      if not ContinueOnRestoreFailure then
        Abort;
      Log('Uninstall will continue with incomplete configuration recovery.');
    end;
  end;
end;

[Messages]
zh.ConfirmUninstall=要卸载 %1 吗？如果多个 Windows 账号使用过此程序，请先在各账号中恢复原 Codex 配置并退出助手。
en.ConfirmUninstall=Uninstall %1? If more than one Windows account used this program, restore the original Codex configuration and quit the app in each account first.
zh.FinishedLabel=KeyDock Connect 已安装。请从 Windows 开始菜单打开 KeyDock Connect。
zh.FinishedLabelNoIcons=KeyDock Connect 已安装。请从 Windows 开始菜单打开 KeyDock Connect。
en.FinishedLabel=KeyDock Connect is installed. Open it from the Windows Start menu.
en.FinishedLabelNoIcons=KeyDock Connect is installed. Open it from the Windows Start menu.

[CustomMessages]
zh.FixedInstallDir=请使用安装包默认的 Program Files 安装目录。
en.FixedInstallDir=Use the default Program Files installation directory.
zh.UpdateAppRunning=更新前请退出 KeyDock Connect，再重试安装。
en.UpdateAppRunning=Exit KeyDock Connect before retrying the update.
zh.OnlineUpdateComplete=KeyDock Connect 更新完成。请从 Windows 开始菜单重新打开。若从免安装版切换到安装版，请点一次“连接并测试”。
en.OnlineUpdateComplete=KeyDock Connect was updated. Open it again from the Windows Start menu. If you switched from the portable edition, click Connect and Test once.
zh.LegacyInstallComplete=新版 KeyDock Connect 已安装，旧版用户目录及其卸载项已保留。请退出旧版，从 %1 打开新版并点击“连接并测试”，更新 Codex 使用的助手路径。
en.LegacyInstallComplete=The new KeyDock Connect is installed. The old per-user installation and uninstall entry were kept. Quit the old app, open the new app at %1, then click Connect and Test to update the helper path used by Codex.
zh.UninstallAppRunning=KeyDock Connect 仍在运行。请从系统托盘退出助手，再重试卸载。
en.UninstallAppRunning=KeyDock Connect is still running. Exit it from the notification area, then retry uninstalling.
zh.ContinueUninstall=部分设置无法自动恢复。继续卸载后，Codex 可能仍引用接入助手，Windows 系统代理设置也可能需要手动调整。是否继续卸载？
en.ContinueUninstall=Some settings could not be restored automatically. After uninstalling, Codex may still reference KeyDock Connect and you may need to adjust the Windows system proxy settings. Continue uninstalling?
