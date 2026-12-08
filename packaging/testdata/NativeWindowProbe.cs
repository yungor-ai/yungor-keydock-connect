using System;
using System.Text;
using System.Drawing;
using System.Drawing.Imaging;
using System.IO;
using System.Runtime.InteropServices;
using System.Security.Cryptography;

public static class KeyDockWindowProbe {
    private delegate bool EnumProc(IntPtr hwnd, IntPtr arg);
    [DllImport("user32.dll")] private static extern bool EnumWindows(EnumProc cb, IntPtr unused);
    [DllImport("user32.dll")] private static extern bool EnumChildWindows(IntPtr parent, EnumProc cb, IntPtr unused);
    [DllImport("user32.dll")] private static extern uint GetWindowThreadProcessId(IntPtr hwnd, out uint process);
    [DllImport("user32.dll", CharSet=CharSet.Unicode)] private static extern int GetClassName(IntPtr hwnd,StringBuilder str,int size);
    [DllImport("user32.dll", CharSet=CharSet.Unicode)] private static extern int GetWindowText(IntPtr hwnd,StringBuilder text,int size);
    [DllImport("user32.dll", CharSet=CharSet.Unicode, EntryPoint="SendMessageTimeoutW")] private static extern IntPtr ReadText(IntPtr hwnd,uint msg,IntPtr size,StringBuilder text,uint flags,uint ms,out IntPtr result);
    [DllImport("user32.dll", CharSet=CharSet.Unicode, EntryPoint="SendMessageTimeoutW")] private static extern IntPtr WriteText(IntPtr hwnd,uint msg,IntPtr size,string text,uint flags,uint ms,out IntPtr result);
    [DllImport("user32.dll", EntryPoint="SendMessageTimeoutW")] private static extern IntPtr Send(IntPtr hwnd,uint msg,IntPtr w,IntPtr l,uint flags,uint ms,out IntPtr result);
    private const uint TimedFlags=0x22; // SMTO_ABORTIFHUNG | SMTO_ERRORONEXIT
    [DllImport("user32.dll", EntryPoint="PostMessageW")] private static extern bool Post(IntPtr hwnd,uint msg,IntPtr w,IntPtr l);
    [DllImport("user32.dll", EntryPoint="GetWindowLongW")] private static extern int GetStyle(IntPtr hwnd,int index);
    [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr hwnd);
    [DllImport("user32.dll")] private static extern bool IsWindowEnabled(IntPtr hwnd);
    [DllImport("user32.dll")] private static extern bool GetWindowRect(IntPtr hwnd,out Rect rect);
    [DllImport("dwmapi.dll")] private static extern int DwmGetWindowAttribute(IntPtr window,int attr,out Rect value,int size);
    [DllImport("user32.dll")] private static extern bool GetClientRect(IntPtr window,out Rect value);
    [DllImport("user32.dll")] private static extern IntPtr GetDC(IntPtr window);
    [DllImport("user32.dll")] private static extern int ReleaseDC(IntPtr window,IntPtr dc);
    [DllImport("gdi32.dll")] private static extern IntPtr SelectObject(IntPtr dc,IntPtr obj);
    [DllImport("gdi32.dll",CharSet=CharSet.Unicode)] private static extern bool GetTextExtentPoint32(IntPtr dc,string text,int length,out Size size);
    [DllImport("user32.dll")] private static extern bool ClientToScreen(IntPtr window,ref Point pt);
    [DllImport("user32.dll")] private static extern IntPtr GetForegroundWindow();
    [DllImport("user32.dll")] private static extern bool SetForegroundWindow(IntPtr hwnd);
    [DllImport("user32.dll")] private static extern IntPtr GetWindow(IntPtr hwnd,uint command);
    [DllImport("user32.dll")] private static extern IntPtr GetParent(IntPtr hwnd);
    [DllImport("user32.dll")] private static extern int GetDlgCtrlID(IntPtr hwnd);
    [DllImport("user32.dll")] private static extern uint GetDpiForWindow(IntPtr hwnd);
    [DllImport("user32.dll")] private static extern IntPtr SetThreadDpiAwarenessContext(IntPtr context);
    [DllImport("user32.dll")] private static extern IntPtr MonitorFromWindow(IntPtr hwnd,uint flags);
    [DllImport("user32.dll",CharSet=CharSet.Unicode)] private static extern bool GetMonitorInfo(IntPtr monitor,ref MonitorInfo info);
    [DllImport("user32.dll")] private static extern bool PrintWindow(IntPtr hwnd,IntPtr hdc,uint flags);
    [DllImport("user32.dll",CharSet=CharSet.Unicode)] private static extern int GetMenuString(IntPtr menu,uint pos,StringBuilder text,int len,uint byPosition);
    [DllImport("user32.dll")] private static extern int GetMenuItemCount(IntPtr menu);
    [DllImport("user32.dll")] private static extern uint GetMenuState(IntPtr menu,uint item,uint byPosition);
    [DllImport("user32.dll")] private static extern int GetSystemMetrics(int index);
    [DllImport("shell32.dll")] private static extern int Shell_NotifyIconGetRect(ref TrayItem id,out Rect box);
    [DllImport("dwmapi.dll")] private static extern int DwmFlush();
    [DllImport("user32.dll")] private static extern bool GetGUIThreadInfo(uint thread,ref GuiInfo info);
    [DllImport("user32.dll",CharSet=CharSet.Unicode)] private static extern IntPtr FindWindowEx(IntPtr parent,IntPtr after,string cls,string caption);
    [DllImport("user32.dll",EntryPoint="FindWindowExW")] private static extern IntPtr FindPopup(IntPtr parent,IntPtr after,IntPtr classAtom,IntPtr caption);
    [DllImport("user32.dll")] private static extern IntPtr WindowFromPoint(Point point);
    [DllImport("user32.dll")] private static extern bool SetCursorPos(int x,int y);
    [DllImport("user32.dll")] private static extern void mouse_event(uint flags,uint dx,uint dy,uint data,UIntPtr extra);
    [DllImport("user32.dll",SetLastError=true)] private static extern uint SendInput(uint count,Input[] inputs,int size);
    [DllImport("user32.dll")] private static extern bool GetMenuItemRect(IntPtr hwnd,IntPtr menu,uint item,out Rect rect);
    [DllImport("user32.dll")] private static extern bool AllowSetForegroundWindow(uint process);
    [DllImport("user32.dll")] private static extern IntPtr GetShellWindow();
    [DllImport("user32.dll")] private static extern IntPtr GetProcessWindowStation();
    [DllImport("user32.dll")] private static extern IntPtr GetThreadDesktop(uint thread);
    [DllImport("user32.dll",CharSet=CharSet.Unicode)] private static extern bool GetUserObjectInformation(IntPtr obj,int index,StringBuilder data,int size,out int needed);
    [DllImport("user32.dll",EntryPoint="GetUserObjectInformationW")] private static extern bool UserFlags(IntPtr obj,int index,out ObjectFlags flags,int size,out int needed);
    [DllImport("kernel32.dll",SetLastError=true)] private static extern Microsoft.Win32.SafeHandles.SafeProcessHandle OpenProcess(uint access,bool inherit,uint pid);
    [DllImport("kernel32.dll",SetLastError=true)] private static extern bool GetExitCodeProcess(Microsoft.Win32.SafeHandles.SafeProcessHandle handle,out uint code);
    [DllImport("kernel32.dll",CharSet=CharSet.Unicode)] private static extern bool QueryFullProcessImageName(Microsoft.Win32.SafeHandles.SafeProcessHandle handle,uint flags,StringBuilder name,ref int length);
    // Retain a query handle before the process exits. Windows PowerShell 5.1's
    // redirected Start-Process can otherwise return null for Process.ExitCode.
    public static Microsoft.Win32.SafeHandles.SafeProcessHandle WatchExit(int pid){
        var h=OpenProcess(0x1000,false,(uint)pid);
        if(h.IsInvalid)throw new System.ComponentModel.Win32Exception(Marshal.GetLastWin32Error());
        return h;
    }
    public static uint ExitStatus(Microsoft.Win32.SafeHandles.SafeProcessHandle handle){
        uint code;
        if(!GetExitCodeProcess(handle,out code))throw new System.ComponentModel.Win32Exception(Marshal.GetLastWin32Error());
        return code;
    }
    [DllImport("kernel32.dll")] private static extern uint GetCurrentThreadId();
    [DllImport("kernel32.dll")] private static extern uint WTSGetActiveConsoleSessionId();
    [StructLayout(LayoutKind.Sequential)] private struct ObjectFlags {public int inherit,reserved;public uint flags;}
    [StructLayout(LayoutKind.Sequential)] private struct GuiInfo {public uint size,flags;public IntPtr active,focus,capture,owner,move,caret;public Rect caretBounds;}
    private static string ObjectName(IntPtr obj){var name=new StringBuilder(128);int needed;return GetUserObjectInformation(obj,2,name,name.Capacity*2,out needed)?name.ToString():"unknown";}
    private static string Describe(IntPtr h){uint pid;GetWindowThreadProcessId(h,out pid);return string.Format("0x{0:x}/{1}/pid{2}",h.ToInt64(),Class(h),pid);}
    public static string DesktopInfo(IntPtr sink){
        uint process;uint thread=GetWindowThreadProcessId(sink,out process);
        var info=new GuiInfo{size=(uint)Marshal.SizeOf(typeof(GuiInfo))};bool got=GetGUIThreadInfo(thread,ref info);
        var station=GetProcessWindowStation();int needed;ObjectFlags flags;UserFlags(station,1,out flags,Marshal.SizeOf(typeof(ObjectFlags)),out needed);
        var windowClasses=new StringBuilder();
        EnumWindows((h,a)=>{uint pid;GetWindowThreadProcessId(h,out pid);if(pid==process || Class(h)=="#32768")windowClasses.AppendFormat(" [{0},visible={1}]",Describe(h),IsWindowVisible(h));return true;},IntPtr.Zero);
        var taskbar=FindWindowEx(IntPtr.Zero,IntPtr.Zero,"Shell_TrayWnd",null);Rect r;bool tray=TrayRect(sink,out r);
        return string.Format("session={0}, console={1}, station={2}, stationVisible={3}, desktop={4}, shell={5}, taskbar={6}/visible={7}, iconRect={8}, foreground={9}, GUIThread={10}/ok={11}/flags=0x{12:x}/active={13}/menuOwner={14}, nativeWindows:{15}",
            System.Diagnostics.Process.GetCurrentProcess().SessionId,WTSGetActiveConsoleSessionId(),ObjectName(station),(flags.flags&1)!=0,ObjectName(GetThreadDesktop(GetCurrentThreadId())),Describe(GetShellWindow()),Describe(taskbar),IsWindowVisible(taskbar),tray,Describe(GetForegroundWindow()),thread,got,info.flags,Describe(info.active),Describe(info.owner),windowClasses);
    }
    public static IntPtr TrayPopup(IntPtr sink){return FindOwnedPopup(sink,"打开 KeyDock Connect");}
    public static IntPtr WindowPopup(IntPtr owner){return FindOwnedPopup(owner,"软件下载");}
    private static IntPtr FindOwnedPopup(IntPtr owner,string firstLabel){
        uint process;uint thread=GetWindowThreadProcessId(owner,out process);
        var gui=new GuiInfo{size=(uint)Marshal.SizeOf(typeof(GuiInfo))};GetGUIThreadInfo(thread,ref gui);
        // 0x8000 is Windows' documented menu-class atom. FindWindowEx also
        // sees system popups omitted by the desktop-app-only EnumWindows API.
        IntPtr h=IntPtr.Zero;
        for(int i=0;i<100;i++){
            h=FindPopup(IntPtr.Zero,h,(IntPtr)0x8000,IntPtr.Zero);
            if(h==IntPtr.Zero)break;
            if(!IsWindowVisible(h))continue;
            uint pid;uint tid=GetWindowThreadProcessId(h,out pid);
            if(pid==process || tid==thread || (gui.owner==owner && MenuLabel(h,0)==firstLabel))return h;
        }
        return IntPtr.Zero;
    }
    [StructLayout(LayoutKind.Sequential)] private struct TrayItem {public uint size; public IntPtr window; public uint id; public Guid guid;}
    [StructLayout(LayoutKind.Sequential)] private struct Rect {public int left,top,right,bottom;}
    [StructLayout(LayoutKind.Sequential)] private struct MonitorInfo {public uint size;public Rect monitor,work;public uint flags;}
    [StructLayout(LayoutKind.Sequential)] private struct Input {public uint type;public InputData data;}
    [StructLayout(LayoutKind.Explicit)] private struct InputData {
        [FieldOffset(0)] public MouseInput mouse; // Supplies the native INPUT union size.
        [FieldOffset(0)] public KeyboardInput keyboard;
    }
    [StructLayout(LayoutKind.Sequential)] private struct MouseInput {
        public int x,y;public uint data,flags,time;public UIntPtr extra;
    }
    [StructLayout(LayoutKind.Sequential)] private struct KeyboardInput {
        public ushort key,scan;public uint flags,time;public UIntPtr extra;
    }
    private static string Class(IntPtr h){var s=new StringBuilder(128);GetClassName(h,s,s.Capacity);return s.ToString();}
    public static string Text(IntPtr h){
        var s=new StringBuilder(8192);IntPtr result;
        return h!=IntPtr.Zero && ReadText(h,13,(IntPtr)s.Capacity,s,TimedFlags,750,out result)!=IntPtr.Zero?s.ToString():"";
    }
    private static string ComboItem(IntPtr h,int index){
        const uint getText=0x0148,getLength=0x0149;
        IntPtr result;
        if(Send(h,getLength,(IntPtr)index,IntPtr.Zero,TimedFlags,750,out result)==IntPtr.Zero)return "";
        long length=result.ToInt64();
        if(length<0 || length>8191)return "";
        var text=new StringBuilder((int)length+1);
        return ReadText(h,getText,(IntPtr)index,text,TimedFlags,750,out result)!=IntPtr.Zero && result.ToInt64()>=0?text.ToString():"";
    }
    private static string Caption(IntPtr h){var s=new StringBuilder(300);GetWindowText(h,s,s.Capacity);return s.ToString();}
    public static IntPtr Window(int process,string cls,string caption){
        IntPtr found=IntPtr.Zero;
        EnumWindows((h,a)=>{uint pid;GetWindowThreadProcessId(h,out pid);
            if(pid!=process || (!string.IsNullOrEmpty(cls) && Class(h)!=cls) || (!string.IsNullOrEmpty(caption) && Caption(h)!=caption)) return true;
            found=h;return false;},IntPtr.Zero);
        return found;
    }
    public static IntPtr Child(IntPtr parent,string kind,string caption){
        IntPtr found=IntPtr.Zero;
        EnumChildWindows(parent,(h,a)=>{var cls=Class(h).ToLowerInvariant();var style=GetStyle(h,-16);
            bool editable=cls=="edit";
            bool hits=(kind=="button" || kind=="any-button" || kind=="visible-button") ? cls=="button" && Text(h)==caption &&
                    (kind=="any-button" || IsWindowVisible(h) && (kind=="visible-button" || IsWindowEnabled(h)))
                : kind=="proxy-mode" ? cls=="combobox" && IsWindowVisible(h) && IsWindowEnabled(h) &&
                    ComboItem(h,0)=="系统代理" && ComboItem(h,1)=="TUN（虚拟网卡）"
                : kind=="server" ? editable && (style & 36)==0
                : kind=="key" ? editable && (style & 32)!=0
                : cls=="static" && IsWindowVisible(h) &&
                    (kind=="label" && Text(h)==caption || kind=="label-prefix" && Text(h).StartsWith(caption,StringComparison.Ordinal));
            if(!hits)return true;
            found=h;return false;},IntPtr.Zero);
        return found;
    }
    public static bool HasVisibleModelRows(IntPtr window,int count){
        const uint getItemCount=0x1004; // LVM_GETITEMCOUNT
        bool found=false;
        EnumChildWindows(window,(h,a)=>{
            if(!Class(h).Equals("SysListView32",StringComparison.OrdinalIgnoreCase) || !IsWindowVisible(h))return true;
            IntPtr rows;
            found=Send(h,getItemCount,IntPtr.Zero,IntPtr.Zero,TimedFlags,750,out rows)!=IntPtr.Zero && rows.ToInt64()==count;
            return !found;
        },IntPtr.Zero);
        return found;
    }
    // Look for a value on the stage's visual row. This also works when the
    // dashboard places all stages in a single Win32 layout grid.
    private static IntPtr RowValue(IntPtr window,string stage,string value,bool exact){
        var name=Child(window,"label",stage);
        Rect title;
        if(name==IntPtr.Zero || !GetWindowRect(name,out title))return IntPtr.Zero;
        var found=IntPtr.Zero;
        EnumChildWindows(window,(h,a)=>{
            Rect item;
            if(!Class(h).Equals("static",StringComparison.OrdinalIgnoreCase) || !IsWindowVisible(h) || !GetWindowRect(h,out item))return true;
            int center=(item.top+item.bottom)/2;
            if(item.left<title.right || center<title.top || center>title.bottom)return true;
            var text=Text(h);
            if(exact?text!=value:!text.Contains(value))return true;
            found=h;return false;
        },IntPtr.Zero);
        return found;
    }
    public static bool CheckStatus(IntPtr window,string stage,string state,string detail){
        return RowValue(window,stage,state,true)!=IntPtr.Zero &&
            (string.IsNullOrEmpty(detail) || RowValue(window,stage,detail,false)!=IntPtr.Zero);
    }
    public static void AssertControlInViewport(IntPtr window,IntPtr control,string description){
        Rect bounds;
        if(control==IntPtr.Zero || !IsWindowVisible(control) || !GetWindowRect(control,out bounds) ||
           bounds.right<=bounds.left || bounds.bottom<=bounds.top){
            throw new Exception("Missing visible native control: "+description);
        }
        // IsWindowVisible checks styles without testing clipping by the scroll viewport.
        for(var parent=GetParent(control);parent!=IntPtr.Zero;parent=GetParent(parent)){
            Rect client;
            var origin=new Point();
            if(!GetClientRect(parent,out client) || !ClientToScreen(parent,ref origin))break;
            client.left+=origin.X; client.right+=origin.X;
            client.top+=origin.Y; client.bottom+=origin.Y;
            if(!Contains(client,bounds))throw new Exception("Native control clipped by its viewport: "+description);
            if(parent==window)return;
        }
        throw new Exception("Could not read native control viewport: "+description);
    }
    public static void AssertReadableLabel(IntPtr window,string text){
        var label=Child(window,"label",text);
        Rect client;
        if(label==IntPtr.Zero || !GetClientRect(label,out client))throw new Exception("Missing visible label: "+text);
        // Measure with the existing STATIC control's font and DPI.
        IntPtr font;
        if(Send(label,0x0031,IntPtr.Zero,IntPtr.Zero,TimedFlags,750,out font)==IntPtr.Zero)
            throw new Exception("Could not read the native label font: "+text);
        var dc=GetDC(label);
        if(dc==IntPtr.Zero)throw new Exception("Could not open the native label drawing context: "+text);
        var previousFont=IntPtr.Zero;
        try{
            if(font!=IntPtr.Zero){
                previousFont=SelectObject(dc,font);
                if(previousFont==IntPtr.Zero)throw new Exception("Could not select the native label font: "+text);
            }
            Size extent;
            if(!GetTextExtentPoint32(dc,text,text.Length,out extent))throw new Exception("Could not measure the native label: "+text);
            int available=client.right-client.left;
            if(available+2<extent.Width)throw new Exception(String.Format("Label is clipped ({0}px available, {1}px needed): {2}",available,extent.Width,text));
        } finally {
            if(previousFont!=IntPtr.Zero)SelectObject(dc,previousFont);
            ReleaseDC(label,dc);
        }
    }
    public static string AssertDialogMessage(IntPtr dialog,IntPtr owner,string text){
        IntPtr previous=SetThreadDpiAwarenessContext((IntPtr)(-4));
        try {
            var label=Child(dialog,"label",text);
            Rect bounds,message;
            if(GetWindow(dialog,4)!=owner || label==IntPtr.Zero || !GetWindowRect(dialog,out bounds) || !GetWindowRect(label,out message)){
                throw new Exception("The owned TUN warning is missing the complete message: "+text);
            }
            var monitor=new MonitorInfo{size=(uint)Marshal.SizeOf(typeof(MonitorInfo))};
            if(!GetMonitorInfo(MonitorFromWindow(dialog,2),ref monitor) || !Contains(monitor.work,bounds) || !Contains(bounds,message)){
                throw new Exception(String.Format("TUN warning y {0}..{1}, message y {2}..{3}, monitor work y {4}..{5}.",
                    bounds.top,bounds.bottom,message.top,message.bottom,monitor.work.top,monitor.work.bottom));
            }
            return String.Format("TUN warning and full message fit in monitor work area y {0}..{1}.",monitor.work.top,monitor.work.bottom);
        } finally {
            if(previous!=IntPtr.Zero)SetThreadDpiAwarenessContext(previous);
        }
    }
    private static bool Contains(Rect outer,Rect inner){
        return inner.left>=outer.left && inner.top>=outer.top && inner.right<=outer.right && inner.bottom<=outer.bottom;
    }
    public static void AssertAlignedChecks(IntPtr window){
        string[] stages={"设备授权","Codex 配置","模型连通","代理连通"};
        int first=-1;
        foreach(var stage in stages){
            var state=RowValue(window,stage,"完成",true);
            if(state==IntPtr.Zero)state=RowValue(window,stage,"跳过",true);
            Rect bounds;
            if(state==IntPtr.Zero || !GetWindowRect(state,out bounds))throw new Exception("Missing check badge: "+stage);
            if(first<0)first=bounds.left;
            if(Math.Abs(bounds.left-first)>2)throw new Exception("Misaligned connection check badge: "+stage);
        }
    }
    public static void Enter(IntPtr h,string v){IntPtr result;if(h==IntPtr.Zero||WriteText(h,12,IntPtr.Zero,v,TimedFlags,2500,out result)==IntPtr.Zero||result==IntPtr.Zero)throw new Exception("Native edit control did not accept input");}
    public static void SelectMode(IntPtr window,int index){
        var combo=Child(window,"proxy-mode",null);
        IntPtr result;
        if(combo==IntPtr.Zero || Send(combo,0x014E,(IntPtr)index,IntPtr.Zero,TimedFlags,2500,out result)==IntPtr.Zero || result.ToInt64()!=index)
            throw new Exception("Native proxy mode selector did not accept the selection");
        // CB_SETCURSEL changes the native selection without notifying its parent.
        int selectionChanged=(1<<16) | (GetDlgCtrlID(combo)&0xffff);
        if(Send(GetParent(combo),0x0111,(IntPtr)selectionChanged,combo,TimedFlags,2500,out result)==IntPtr.Zero)
            throw new TimeoutException("Native proxy mode selection did not notify the window");
    }
    public static void Click(IntPtr h){if(h==IntPtr.Zero)throw new Exception("Native button not available");IntPtr result;if(Send(h,0xF5,IntPtr.Zero,IntPtr.Zero,TimedFlags,4000,out result)==IntPtr.Zero)throw new TimeoutException("Native button did not respond");}
    public static void ClickForModal(IntPtr h){
        if(h==IntPtr.Zero || !Post(h,0xF5,IntPtr.Zero,IntPtr.Zero))throw new Exception("Could not open the native dialog");
    }
    public static bool SetDiagnosticFileName(IntPtr dialog,string path){
        // The pre-filled name identifies the edit box independently of the
        // Windows display language and the shell's file-name control ID.
        IntPtr edit=IntPtr.Zero;
        EnumChildWindows(dialog,(h,a)=>{
            if(!Class(h).Equals("Edit",StringComparison.OrdinalIgnoreCase) || !Text(h).StartsWith("KeyDockConnect-diagnostics-",StringComparison.Ordinal))return true;
            edit=h;
            return false;
        },IntPtr.Zero);
        if(edit==IntPtr.Zero)return false;
        if(GetForegroundWindow()!=dialog)SetForegroundWindow(dialog);
        if(GetForegroundWindow()!=dialog)return false;
        uint process;
        var thread=GetWindowThreadProcessId(dialog,out process);
        var gui=new GuiInfo{size=(uint)Marshal.SizeOf(typeof(GuiInfo))};
        if(!GetGUIThreadInfo(thread,ref gui) || gui.focus!=edit){
            ClickVisibleControl(edit);
            return false;
        }

        // The shell caches filename changes internally. Use actual keyboard
        // input to reach that code path instead of replacing HWND text.
        const uint keyUp=2,unicode=4;
        var input=new Input[4+2*path.Length];
        input[0]=KeyInput(0x11,0,0); // Ctrl+A
        input[1]=KeyInput(0x41,0,0);
        input[2]=KeyInput(0x41,0,keyUp);
        input[3]=KeyInput(0x11,0,keyUp);
        for(int i=0;i<path.Length;i++){
            input[4+2*i]=KeyInput(0,path[i],unicode);
            input[5+2*i]=KeyInput(0,path[i],unicode|keyUp);
        }
        var sent=SendInput((uint)input.Length,input,Marshal.SizeOf(typeof(Input)));
        if(sent!=input.Length)throw new Exception("Windows did not deliver the full filename keyboard input.");
        var deadline=System.Diagnostics.Stopwatch.StartNew();
        while(deadline.ElapsedMilliseconds<2500){
            if(Text(edit)==path)return true;
            System.Threading.Thread.Sleep(25);
        }
        throw new Exception("The focused filename editor did not retain the typed path.");
    }
    private static Input KeyInput(ushort key,ushort scan,uint flags){
        return new Input{type=1,data=new InputData{keyboard=new KeyboardInput{key=key,scan=scan,flags=flags}}};
    }
    public static string AcceptFileDialog(IntPtr owner,IntPtr dialog){
        const uint gwOwner=4,bmClick=0xF5;
        const int idOk=1;
        if(dialog==IntPtr.Zero || GetWindow(dialog,gwOwner)!=owner || !IsWindowVisible(dialog))
            throw new Exception("The native file dialog is not visible and owned by the setup window.");
        IntPtr save=IntPtr.Zero;
        EnumChildWindows(dialog,(h,a)=>{
            if(GetDlgCtrlID(h)!=idOk || !Class(h).Equals("Button",StringComparison.OrdinalIgnoreCase) ||
                !IsWindowVisible(h) || !IsWindowEnabled(h))return true;
            save=h;
            return false;
        },IntPtr.Zero);
        if(save==IntPtr.Zero)throw new Exception("The native file dialog has no enabled Save button (IDOK).");
        string title=Caption(dialog),label=Text(save);
        if(GetForegroundWindow()!=dialog)SetForegroundWindow(dialog);
        bool clicked=GetForegroundWindow()==dialog && ClickVisibleControl(save);
        if(!clicked && !Post(save,bmClick,IntPtr.Zero,IntPtr.Zero))
            throw new Exception("Could not activate the native Save button.");
        return String.Format("Accepted owned dialog \"{0}\" using Save control ID {1} (\"{2}\") by {3}",title,idOk,label,clicked?"physical click":"button message");
    }
    public static string VisibleDialogs(int process){
        var info=new StringBuilder();
        EnumWindows((h,a)=>{
            uint pid;
            GetWindowThreadProcessId(h,out pid);
            if(pid==process && Class(h)=="#32770" && IsWindowVisible(h))
                info.AppendFormat(" [{0} title=\"{1}\"]",Describe(h),Caption(h));
            return true;
        },IntPtr.Zero);
        return "Visible native dialogs:"+(info.Length==0?" none":info.ToString());
    }
    public static void HideViaClose(IntPtr h){Post(h,0x10,IntPtr.Zero,IntPtr.Zero);}
    public static void SelectTray(IntPtr sink){if(sink==IntPtr.Zero)throw new Exception("No native tray callback window");Post(sink,0x403,IntPtr.Zero,(IntPtr)0x400);}
    public static Guid TrayGuid(IntPtr sink){
        uint pid;
        if(GetWindowThreadProcessId(sink,out pid)==0)return Guid.Empty;
        var name=new StringBuilder(32768);
        int length=name.Capacity;
        using(var process=OpenProcess(0x1000,false,pid)){
            if(process.IsInvalid || !QueryFullProcessImageName(process,0,name,ref length))return Guid.Empty;
        }
        var path=Path.GetFullPath(name.ToString()).ToLowerInvariant();
        var bytes=new byte[16];
        using(var sha=SHA256.Create()){
            var hash=sha.ComputeHash(Encoding.UTF8.GetBytes("ai.yungor.keydock-connect.tray\0"+path));
            Array.Copy(hash,bytes,bytes.Length);
        }
        bytes[7]=(byte)((bytes[7]&0x0f)|0x80);
        bytes[8]=(byte)((bytes[8]&0x3f)|0x80);
        return new Guid(bytes);
    }
    private static bool TrayRect(IntPtr sink,out Rect box){
        var guid=TrayGuid(sink);
        if(guid==Guid.Empty){box=new Rect();return false;}
        var item=new TrayItem {size=(uint)Marshal.SizeOf(typeof(TrayItem)),guid=guid};
        return Shell_NotifyIconGetRect(ref item,out box)==0 && box.right>box.left && box.bottom>box.top;
    }
    public static bool HasGuidTray(IntPtr sink){
        Rect box;
        return TrayRect(sink,out box);
    }
    private static bool MouseClick(Point point,bool right) {
        if(!SetCursorPos(point.X,point.Y))return false;
        mouse_event(right?0x08U:0x02U,0,0,0,UIntPtr.Zero);
        mouse_event(right?0x10U:0x04U,0,0,0,UIntPtr.Zero);
        return true;
    }
    private static bool ClickVisibleControl(IntPtr control){
        var priorDpi=SetThreadDpiAwarenessContext((IntPtr)(-4));
        try{
            Rect r;
            if(!GetWindowRect(control,out r))return false;
            var pt=new Point((r.left+r.right)/2,(r.top+r.bottom)/2);
            return WindowFromPoint(pt)==control && MouseClick(pt,false);
        }finally{
            if(priorDpi!=IntPtr.Zero)SetThreadDpiAwarenessContext(priorDpi);
        }
    }
    public static bool RightClickTrayIcon(IntPtr sink) {
        Rect r;if(!TrayRect(sink,out r))return false;
        var pt=new Point((r.left+r.right)/2,(r.top+r.bottom)/2);
        uint shell=0,hit=0;
        GetWindowThreadProcessId(GetShellWindow(),out shell);
        GetWindowThreadProcessId(WindowFromPoint(pt),out hit);
        if(shell==0 || shell!=hit)return false;
        return MouseClick(pt,true);
    }
    public static void OpenTrayMenu(IntPtr sink) {
        Rect box; int x,y;
        if(TrayRect(sink,out box)) { x=(box.left+box.right)/2; y=box.top-2; }
        else { x=GetSystemMetrics(0)-24; y=GetSystemMetrics(1)-48; }
        uint process;GetWindowThreadProcessId(sink,out process);AllowSetForegroundWindow(process);
        if(!Post(sink,0x403,(IntPtr)((x & 65535)|((y & 65535)<<16)),(IntPtr)0x7B))throw new Exception("Could not post shell context menu callback");
    }
    private const uint MenuByPosition=0x400;
    private const uint MenuUnavailable=0x803; // MF_SEPARATOR | MF_DISABLED | MF_GRAYED
    private static IntPtr PopupMenu(IntPtr popup){
        IntPtr menu;
        if(Send(popup,0x1e1,IntPtr.Zero,IntPtr.Zero,TimedFlags,1200,out menu)==IntPtr.Zero || menu==IntPtr.Zero)
            throw new TimeoutException("Native popup menu did not respond");
        return menu;
    }
    private static string ReadMenuLabel(IntPtr menu,int index){
        var label=new StringBuilder(200);
        GetMenuString(menu,(uint)index,label,label.Capacity,MenuByPosition);
        return label.ToString();
    }
    public static string MenuLabel(IntPtr popup,int index){return ReadMenuLabel(PopupMenu(popup),index);}
    public static string[] MenuLabels(IntPtr popup){
        var menu=PopupMenu(popup);
        var count=GetMenuItemCount(menu);
        if(count<0)throw new Exception("Could not count native popup menu items");
        var labels=new string[count];
        for(int index=0;index<count;index++) labels[index]=ReadMenuLabel(menu,index);
        return labels;
    }
    private static bool MenuItemEnabled(IntPtr menu,int index){
        return (GetMenuState(menu,(uint)index,MenuByPosition)&MenuUnavailable)==0;
    }
    public static bool IsMenuItemEnabled(IntPtr popup,int index){return MenuItemEnabled(PopupMenu(popup),index);}
    public static void ChooseMenuItem(IntPtr popup,string label){
        var menu=PopupMenu(popup);
        int count=GetMenuItemCount(menu), index=0;
        for(;index<count;index++) if(ReadMenuLabel(menu,index)==label)break;
        if(index>=count || !MenuItemEnabled(menu,index))throw new Exception("Native popup action unavailable: "+label);

        var priorDpi=SetThreadDpiAwarenessContext((IntPtr)(-4));
        try {
            Rect bounds;
            if(GetMenuItemRect(IntPtr.Zero,menu,(uint)index,out bounds)){
                var point=new Point((bounds.left+bounds.right)/2,(bounds.top+bounds.bottom)/2);
                if(WindowFromPoint(point)==popup && MouseClick(point,false))return;
            }
        }finally{
            if(priorDpi!=IntPtr.Zero)SetThreadDpiAwarenessContext(priorDpi);
        }

        // CI can expose native menus without a hittable desktop surface.
        bool last=index==count-1;
        if(!Post(popup,0x100,(IntPtr)(last?0x23:0x24),IntPtr.Zero))throw new Exception("Could not focus the edge of the popup menu");
        for(int preceding=0;!last && preceding<index;preceding++){
            if(ReadMenuLabel(menu,preceding).Length>0 && !Post(popup,0x100,(IntPtr)0x28,IntPtr.Zero))
                throw new Exception("Could not move through the native popup menu");
        }
        if(!Post(popup,0x100,(IntPtr)0x0d,IntPtr.Zero))throw new Exception("Could not select the native popup action: "+label);
    }
    public static void ExitViaMenu(IntPtr pop){
        IntPtr menu;Rect r;
        if(Send(pop,0x1e1,IntPtr.Zero,IntPtr.Zero,TimedFlags,1200,out menu)!=IntPtr.Zero &&
           GetMenuItemRect(IntPtr.Zero,menu,1,out r)){
            var pt=new Point((r.left+r.right)/2,(r.top+r.bottom)/2);
            if(WindowFromPoint(pt)==pop && MouseClick(pt,false))return;
        }
        Post(pop,0x100,(IntPtr)0x23,IntPtr.Zero);Post(pop,0x100,(IntPtr)0x0D,IntPtr.Zero);
    }
    // Some runner sessions expose a window surface but no usable desktop
    // framebuffer. Reject empty captures instead of publishing a black PNG.
    private static bool HasContent(Bitmap image,Rectangle area) {
        var seen=new bool[4096]; int colors=0,light=0,dark=255;
        for(int y=area.Top;y<area.Bottom;y+=2) for(int x=area.Left;x<area.Right;x+=2){
            var c=image.GetPixel(x,y); int l=(c.R*3+c.G*6+c.B)/10;
            light=Math.Max(light,l); dark=Math.Min(dark,l);
            int bin=(c.R/16)*256+(c.G/16)*16+c.B/16;
            if(!seen[bin]){seen[bin]=true;colors++;}
            if(light-dark>=48 && colors>=4) return true;
        }
        return false;
    }
    private static void BoundedCapture(Action capture){
        Exception failure=null;
        var thread=new System.Threading.Thread(new System.Threading.ThreadStart(delegate(){try{SetThreadDpiAwarenessContext((IntPtr)(-4));capture();}catch(Exception e){failure=e;}}));
        thread.IsBackground=true;thread.Start();
        if(!thread.Join(8000))throw new TimeoutException("Native screenshot timed out");
        if(failure!=null)throw new Exception("Native capture failed: "+failure.Message,failure);
    }
    public static void Capture(IntPtr hwnd,string path,string heading){Capture(hwnd,path,heading,26);}
    public static void Capture(IntPtr hwnd,string path,string heading,int minHeadingRowHeight){
        BoundedCapture(delegate(){CaptureWindow(hwnd,path,heading,minHeadingRowHeight);});
    }

    private static void SaveWindow(Bitmap image,string path,IntPtr hwnd,Rectangle frame,string heading,string source,int minHeadingRowHeight){
        image.Save(path,ImageFormat.Png);
        if(String.IsNullOrEmpty(heading))return;
        IntPtr label=IntPtr.Zero;
        EnumChildWindows(hwnd,(h,a)=>{
            if(Class(h).Equals("static",StringComparison.OrdinalIgnoreCase) && IsWindowVisible(h) && Text(h)==heading){
                label=h;return false;
            }
            return true;
        },IntPtr.Zero);
        Rect inner,parent;
        if(label==IntPtr.Zero || !GetWindowRect(label,out inner) || !GetWindowRect(GetParent(label),out parent))
            throw new Exception("The visible heading STATIC was not found");
        var area=Rectangle.FromLTRB(inner.left-frame.Left,inner.top-frame.Top,inner.right-frame.Left,inner.bottom-frame.Top);
        var row=Rectangle.FromLTRB(parent.left-frame.Left,parent.top-frame.Top,parent.right-frame.Left,parent.bottom-frame.Top);
        var dpi=(int)GetDpiForWindow(label);
        int top=area.Bottom,bottom=area.Top-1;
        if(new Rectangle(Point.Empty,image.Size).Contains(area)){
            for(int y=area.Top;y<area.Bottom;y++)for(int x=area.Left;x<area.Right;x++){
                var c=image.GetPixel(x,y);
                if(c.R<140 && c.G<140 && c.B<140){top=Math.Min(top,y);bottom=Math.Max(bottom,y);break;}
            }
        }
        int ink=Math.Max(0,bottom-top+1);
        Console.WriteLine("Heading capture: {0}, DPI {1}, row {2}, STATIC {3}, visible ink y {4}..{5} ({6} px)",source,dpi,row,area,top,bottom,ink);
        if(dpi<=0 || area.Height*96<12*dpi || row.Height*96<minHeadingRowHeight*dpi || !row.Contains(area) || ink*96<10*dpi){
            throw new Exception("The native title is clipped or its text was not painted in full");
        }
    }
    private static void CaptureWindow(IntPtr hwnd,string path,string heading=null,int minHeadingRowHeight=0){
        DwmFlush();
        Rect r;if(!GetWindowRect(hwnd,out r))throw new Exception("Cannot read native window bounds");
        var window=Rectangle.FromLTRB(r.left,r.top,r.right,r.bottom);
        var visible=window;
        Rect frame;
        // DWMWA_EXTENDED_FRAME_BOUNDS removes the invisible resize borders.
        if(DwmGetWindowAttribute(hwnd,9,out frame,Marshal.SizeOf(typeof(Rect)))==0){
            var bounds=Rectangle.FromLTRB(frame.left,frame.top,frame.right,frame.bottom);
            if(bounds.Width>0 && bounds.Height>0 && window.Contains(bounds))visible=bounds;
        }
        if(visible==window && (GetStyle(hwnd,-16)&0x40000)!=0){
            // Noncomposited sessions can report the full resize rect. Keep the
            // caption while trimming side and bottom frames to client bounds.
            Rect client;var origin=new Point();
            if(GetClientRect(hwnd,out client) && ClientToScreen(hwnd,ref origin)){
                var bounds=Rectangle.FromLTRB(origin.X,window.Top,origin.X+client.right,origin.Y+client.bottom);
                if(bounds.Width>0 && bounds.Height>0 && window.Contains(bounds))visible=bounds;
            }
        }
        if(GetForegroundWindow()==hwnd){
            try{
                using(var screen=new Bitmap(visible.Width,visible.Height,PixelFormat.Format24bppRgb)){
                    using(var g=Graphics.FromImage(screen))g.CopyFromScreen(visible.Location,Point.Empty,screen.Size);
                    if(HasContent(screen,new Rectangle(Point.Empty,screen.Size))){SaveWindow(screen,path,hwnd,visible,heading,"desktop",minHeadingRowHeight);return;}
                }
            }catch(System.ComponentModel.Win32Exception){ /* Session may lack a readable desktop. */ }
        }
        // Render the window at its HWND origin, then retain just its visible frame.
        using(var surface=new Bitmap(window.Width,window.Height,PixelFormat.Format24bppRgb)){
            bool ok;
            using(var graphics=Graphics.FromImage(surface)){
                var dc=graphics.GetHdc();
                try {ok=PrintWindow(hwnd,dc,2);} finally {graphics.ReleaseHdc(dc);}
            }
            var crop=visible;crop.Offset(-window.Left,-window.Top);
            if(!ok || !HasContent(surface,crop))throw new Exception("Windows returned an empty native window capture");
            using(var result=surface.Clone(crop,PixelFormat.Format24bppRgb))SaveWindow(result,path,hwnd,visible,heading,"PrintWindow",minHeadingRowHeight);
        }
    }
    public static void CaptureTray(IntPtr popup,IntPtr sink,string path){BoundedCapture(delegate(){CaptureTrayWindow(popup,sink,path);});}
    private static void CaptureTrayWindow(IntPtr popup,IntPtr sink,string path) {
        DwmFlush();
        Rect p;if(!GetWindowRect(popup,out p))throw new Exception("Cannot read the open tray menu");
        var menu=Rectangle.FromLTRB(p.left,p.top,p.right,p.bottom);
        var frame=menu; Rect icon;
        if(TrayRect(sink,out icon)) {
            var combined=Rectangle.Union(menu,Rectangle.FromLTRB(icon.left,icon.top,icon.right,icon.bottom));
            if(combined.Width<=menu.Width+180 && combined.Height<=menu.Height+120) frame=combined;
        }
        frame.Inflate(14,14);
        var desktop=new Rectangle(GetSystemMetrics(76),GetSystemMetrics(77),GetSystemMetrics(78),GetSystemMetrics(79));
        frame.Intersect(desktop);
        if(frame.Contains(menu)){
            try {
                using(var shot=new Bitmap(frame.Width,frame.Height,PixelFormat.Format24bppRgb)){
                    using(var g=Graphics.FromImage(shot))g.CopyFromScreen(frame.Left,frame.Top,0,0,shot.Size);
                    var inside=menu;inside.Offset(-frame.Left,-frame.Top);inside.Inflate(-3,-3);
                    if(HasContent(shot,inside)){shot.Save(path,ImageFormat.Png);return;}
                }
            } catch(System.ComponentModel.Win32Exception) { /* Try the actual popup HWND below. */ }
        }
        // No visible shell pixels in this session. Capture the native menu itself.
        CaptureWindow(popup,path);
    }
}
