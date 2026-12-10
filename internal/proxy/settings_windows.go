package proxy

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"
	"unsafe"

	"github.com/yungor-ai/yungor-keydock-connect/internal/atomicfile"
	"github.com/yungor-ai/yungor-keydock-connect/internal/codex"
	"golang.org/x/sys/windows"
)

var (
	wininet     = windows.NewLazySystemDLL("wininet.dll")
	queryOption = wininet.NewProc("InternetQueryOptionW")
	setOption   = wininet.NewProc("InternetSetOptionW")
	globalFree  = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalFree")
)

type connOption struct {
	ID    uint32
	Value uintptr
}
type connList struct {
	Size        uint32
	Connection  *uint16
	Count       uint32
	OptionError uint32
	Options     *connOption
}

const (
	perConnectionOption            = 75
	proxyFlagsUI                   = 10
	windowsProxySettingsReadFailed = "无法读取 Windows 当前用户代理设置"
)

type windowsSettingsReadError struct{ cause error }

func (e windowsSettingsReadError) Error() string {
	return windowsProxySettingsReadFailed
}
func (e windowsSettingsReadError) Unwrap() error { return e.cause }

func queryWindowsProxyOptions(opts []connOption) error {
	list := connList{Count: uint32(len(opts)), Options: &opts[0]}
	list.Size = uint32(unsafe.Sizeof(list))
	size := list.Size
	ok, _, callErr := queryOption.Call(0, perConnectionOption, uintptr(unsafe.Pointer(&list)), uintptr(unsafe.Pointer(&size)))
	runtime.KeepAlive(&list)
	if ok == 0 {
		return windowsSettingsReadError{callErr}
	}
	return nil
}

func currentWindowsProxyFlags() (uint32, error) {
	options := [1]connOption{{ID: proxyFlagsUI}}
	if err := queryWindowsProxyOptions(options[:]); err != nil {
		return 0, err
	}
	return uint32(options[0].Value), nil
}

func currentSettings() (settings, error) {
	opts := [3]connOption{{ID: proxyFlagsUI}, {ID: 2}, {ID: 3}} // FLAGS_UI, PROXY_SERVER, PROXY_BYPASS
	err := queryWindowsProxyOptions(opts[:])
	read := func(o *connOption) string {
		ptr := *(**uint16)(unsafe.Pointer(&o.Value))
		if ptr == nil {
			return ""
		}
		defer globalFree.Call(o.Value)
		return windows.UTF16PtrToString(ptr)
	}
	server, bypass := read(&opts[1]), read(&opts[2])
	if err != nil {
		return settings{}, err
	}
	return settings{Flags: uint32(opts[0].Value), Server: server, Bypass: bypass}, nil
}

func applySettings(s settings) error {
	server, e1 := windows.UTF16PtrFromString(s.Server)
	bypass, e2 := windows.UTF16PtrFromString(s.Bypass)
	if e1 != nil || e2 != nil {
		return errors.New("Windows 代理设置无效")
	}
	opts := [3]connOption{{ID: 1, Value: uintptr(s.Flags)}, {ID: 2, Value: uintptr(unsafe.Pointer(server))}, {ID: 3, Value: uintptr(unsafe.Pointer(bypass))}}
	list := connList{Count: 3, Options: &opts[0]}
	list.Size = uint32(unsafe.Sizeof(list))
	ok, _, _ := setOption.Call(0, perConnectionOption, uintptr(unsafe.Pointer(&list)), uintptr(list.Size))
	runtime.KeepAlive(server)
	runtime.KeepAlive(bypass)
	runtime.KeepAlive(&opts)
	if ok == 0 {
		return errors.New("Windows 未接受当前用户代理设置")
	}
	changed, _, _ := setOption.Call(0, 39, 0, 0) // INTERNET_OPTION_SETTINGS_CHANGED
	refresh, _, _ := setOption.Call(0, 37, 0, 0) // INTERNET_OPTION_REFRESH
	if changed == 0 || refresh == 0 {
		return errors.New("Windows 代理设置已写入，但刷新失败")
	}
	return nil
}

func (m *Manager) journalPath() string { return filepath.Join(m.stateDir, "system-proxy.dpapi") }
func (m *Manager) record(j ownership) error {
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	data, err = codex.Protect(data)
	if err != nil {
		return err
	}
	return atomicfile.Write(m.journalPath(), data, 0600)
}
func (m *Manager) Recover() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running != nil {
		return nil
	}
	if m.pendingTUN != nil {
		if err := m.closeChild(m.pendingTUN); err != nil {
			return err
		}
	}
	err := m.recoverLocked()
	m.pruneRuntime()
	return err
}
func (m *Manager) recoverLocked() (resultErr error) {
	started := time.Now()
	defer func() { m.logStage("proxy.settings_restore", started, resultErr) }()
	data, err := os.ReadFile(m.journalPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err = codex.Unprotect(data)
	if err != nil {
		return err
	}
	var j ownership
	if json.Unmarshal(data, &j) != nil || j.Owned.Server == "" {
		return errors.New("Windows 代理恢复记录已损坏")
	}
	now, err := currentSettings()
	if err != nil {
		return err
	}
	if replacement, needed := j.restore(now); needed {
		if err = applySettings(replacement); err != nil {
			return err
		}
	}
	return os.Remove(m.journalPath())
}
