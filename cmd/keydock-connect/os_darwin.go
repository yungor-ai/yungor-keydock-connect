//go:build darwin && arm64 && cgo

package main

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework AppKit -framework UniformTypeIdentifiers
#include <stdlib.h>
#include "window_darwin.h"
*/
import "C"

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/yungor-ai/yungor-keydock-connect/internal/desktop"
	"github.com/yungor-ai/yungor-keydock-connect/internal/proxy"
	"golang.org/x/sys/unix"
)

const supported = true

// AppKit must start on the OS main thread.
func init() { runtime.LockOSThread() }

func lockInstance(dir string) (*os.File, bool, error) {
	file, err := os.OpenFile(filepath.Join(dir, "window.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, false, err
	}
	err = unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return file, false, nil
	}
	if err != nil {
		file.Close()
		return nil, false, err
	}
	return file, true, nil
}

func uninstalling() bool { return false }

func reopenWindow(string) error {
	C.kdReopenWindow()
	return nil
}

func displayError(message string) {
	value := C.CString(message)
	defer C.free(unsafe.Pointer(value))
	C.kdShowError(value)
}

type macWindow struct {
	controller     *desktop.Controller
	lifetime       context.Context
	stop           context.CancelFunc
	actionLifetime context.Context
	stopActions    context.CancelFunc
	actions        sync.WaitGroup
	stateUpdate    sync.Mutex
	modelCheckMu   sync.Mutex
	stopModelCheck context.CancelFunc
	update         macUpdate
	closeOnce      sync.Once
	closeErr       error
}

// closeController shuts the proxy down exactly once. The quit path and the
// window teardown both reach it, and the recorded shutdown must not repeat.
func (current *macWindow) closeController() error {
	current.closeOnce.Do(func() { current.closeErr = current.controller.Close() })
	return current.closeErr
}

// Cocoa calls the exported functions on its main thread. Workers only publish
// updates through functions that dispatch back onto the main queue.
var window *macWindow

func runWindow(_ string, controller *desktop.Controller) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	current := &macWindow{controller: controller, lifetime: ctx, stop: cancel}
	window = current
	kdMacResumeActions()
	go controller.RefreshSubscriptions(ctx, func() { current.publishState(false) })
	C.kdRunWindow()
	return current.closeController()
}

func (current *macWindow) publishState(initial bool) desktop.State {
	// Fetch and queue one snapshot at a time so an async refresh cannot paint
	// an older selection after a newer local save or enrollment.
	current.stateUpdate.Lock()
	defer current.stateUpdate.Unlock()
	state := current.controller.State()
	var server *C.char
	if initial {
		server = C.CString(state.ServerURL)
		defer C.free(unsafe.Pointer(server))
	}
	device := C.CString(state.Device)
	account := C.CString(state.Account)
	active := ""
	if state.Configured {
		active = state.Model
	}
	activeModel := C.CString(active)
	assignedModel := C.CString(state.AssignedModel)
	options, _ := json.Marshal(state.ModelOptions)
	modelOptions := C.CString(string(options))
	modelOptionsError := C.CString(state.ModelOptionsError)
	updatedAt := C.CString(formatMacSubscriptionTime(state.SubscriptionUpdatedAt))
	defer C.free(unsafe.Pointer(device))
	defer C.free(unsafe.Pointer(account))
	defer C.free(unsafe.Pointer(activeModel))
	defer C.free(unsafe.Pointer(assignedModel))
	defer C.free(unsafe.Pointer(modelOptions))
	defer C.free(unsafe.Pointer(modelOptionsError))
	defer C.free(unsafe.Pointer(updatedAt))
	C.kdSetState(server, device, account, activeModel, assignedModel, modelOptions, modelOptionsError, C.ulonglong(state.ModelEnrollment), cFlag(state.Paired),
		cFlag(state.Restorable), cFlag(state.Subscription), cProxyMode(state.ProxyMode), updatedAt, cFlag(state.SubscriptionRefreshFailed))
	// AppKit displays model check times to the second.
	for i := range state.ModelChecks {
		state.ModelChecks[i].CheckedAt = state.ModelChecks[i].CheckedAt.Truncate(time.Second)
	}
	checks, _ := json.Marshal(state.ModelChecks)
	modelChecks := C.CString(string(checks))
	defer C.free(unsafe.Pointer(modelChecks))
	C.kdSetModelChecks(modelChecks, cFlag(state.ModelChecksRunning), cFlag(state.ModelChecksAvailable))
	return state
}

func (current *macWindow) refreshModels(ctx context.Context) {
	defer C.kdChangeModelRefreshes(-1)
	_ = current.controller.RefreshModels(ctx)
	current.publishState(false)
}

//export kdMacCheckModels
func kdMacCheckModels() {
	current := window
	current.modelCheckMu.Lock()
	if current.stopModelCheck != nil {
		current.modelCheckMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(current.actionLifetime)
	current.stopModelCheck = cancel
	current.modelCheckMu.Unlock()
	current.actions.Add(1)
	go func() {
		defer current.actions.Done()
		err := current.controller.CheckModels(ctx, func() { current.publishState(false) })
		cancel()
		current.modelCheckMu.Lock()
		current.stopModelCheck = nil
		current.modelCheckMu.Unlock()
		current.publishState(false)
		message, failed := "文本调用检测完成。", false
		switch {
		case errors.Is(err, context.Canceled):
			message = "已停止检测。"
		case err != nil:
			message, failed = err.Error(), true
		}
		value := C.CString(message)
		defer C.free(unsafe.Pointer(value))
		C.kdFinishModelChecks(value, cFlag(failed))
	}()
}

//export kdMacCancelModelChecks
func kdMacCancelModelChecks() {
	current := window
	current.modelCheckMu.Lock()
	defer current.modelCheckMu.Unlock()
	if current.stopModelCheck != nil {
		current.stopModelCheck()
	}
}

func cProxyMode(mode proxy.Mode) C.int {
	switch mode {
	case proxy.ModeSystem:
		return C.KD_PROXY_SYSTEM
	case proxy.ModeTUN:
		return C.KD_PROXY_TUN
	default:
		return C.KD_PROXY_INACTIVE
	}
}

func formatMacSubscriptionTime(updatedAt time.Time) string {
	if updatedAt.IsZero() {
		return ""
	}
	return updatedAt.Local().Format("2006-01-02 15:04:05")
}

func cFlag(value bool) C.int {
	if value {
		return 1
	}
	return 0
}

func publishMacCheck(check desktop.Check) {
	var row C.int
	switch check.Stage {
	case "device":
		row = C.KD_CHECK_DEVICE
	case "codex":
		row = C.KD_CHECK_CODEX
	case "model":
		row = C.KD_CHECK_MODEL
	case "proxy":
		row = C.KD_CHECK_PROXY
	case "google":
		row = C.KD_CHECK_GOOGLE
	case "egress":
		row = C.KD_CHECK_EGRESS
	default:
		return
	}
	status := C.CString(check.Status)
	message := C.CString(check.Message)
	hint := C.CString(check.Hint)
	defer C.free(unsafe.Pointer(status))
	defer C.free(unsafe.Pointer(message))
	defer C.free(unsafe.Pointer(hint))
	C.kdSetCheck(row, status, message, hint)
}

//export kdMacReady
func kdMacReady() {
	current := window
	ctx := current.actionLifetime
	current.actions.Add(1)
	go func() {
		defer current.actions.Done()
		state := current.publishState(true)
		if state.Paired {
			C.kdChangeModelRefreshes(1)
			current.refreshModels(ctx)
		}
	}()
	go current.controller.WatchNetwork(current.lifetime, publishMacCheck)
}

//export kdMacRecheckNetwork
func kdMacRecheckNetwork() {
	window.controller.RecheckNetwork()
}

//export kdMacProxyMode
func kdMacProxyMode() C.int { return cProxyMode(window.controller.ActiveProxyMode()) }

//export kdMacCodexConfigFolder
func kdMacCodexConfigFolder() *C.char {
	dir, err := window.controller.EnsureCodexConfigFolder()
	if err != nil {
		return nil
	}
	return C.CString(dir)
}

//export kdMacCodexHome
func kdMacCodexHome() *C.char {
	return C.CString(window.controller.CodexHome())
}

//export kdMacAction
func kdMacAction(action C.int, first, second *C.char) {
	firstValue, secondValue := C.GoString(first), C.GoString(second)
	current := window
	ctx := current.actionLifetime
	current.actions.Add(1)
	go func() {
		defer current.actions.Done()
		controller := current.controller
		if action == C.KD_REFRESH_MODELS {
			current.refreshModels(ctx)
			return
		}
		if ctx.Err() != nil {
			return
		}
		var err error
		var message string
		var deviceFailure string
		var deviceAuthorized bool
		publishAccessCheck := func(check desktop.Check) {
			if check.Stage == "device" {
				deviceAuthorized = check.Status == "ok"
				if check.Status == "failed" {
					deviceFailure = check.Message
				}
			}
			publishMacCheck(check)
		}
		switch action {
		case C.KD_CONNECT:
			err = controller.Connect(ctx, firstValue, secondValue, publishAccessCheck)
			message = "连接检查已完成，可在下方查看分项结果。"
		case C.KD_RECHECK_ACCESS:
			err = controller.RecheckAccess(ctx, publishAccessCheck)
			message = "设备接入检查已完成。"
		case C.KD_SELECT_MODEL:
			previous := controller.State()
			publishMacCheck(desktop.Check{Stage: "codex", Status: "running", Message: "正在保存本机默认模型…"})
			err = controller.SelectModel(ctx, firstValue)
			if err == nil {
				publishMacCheck(desktop.Check{Stage: "codex", Status: "ok", Message: "已保存本机默认模型：" + firstValue})
				message = "已保存本机默认模型。"
				if !previous.Configured || previous.Model != firstValue {
					publishMacCheck(desktop.Check{Stage: "model", Status: "pending", Message: "点击「重新检查接入」测试当前模型"})
					message = "已保存。可点击「重新检查接入」测试模型。"
				}
			} else {
				publishMacCheck(desktop.Check{Stage: "codex", Status: "failed", Message: err.Error()})
			}
		case C.KD_PROXY:
			enable := firstValue == "on"
			mode := proxy.Mode(secondValue)
			message, err = setMacProxyMode(ctx, controller, enable, mode)
		case C.KD_RESTORE:
			err = controller.Restore()
			message = "已恢复原 Codex 配置"
		case C.KD_RESET_CODEX_LOGIN:
			err = controller.ResetCodexLogin(ctx)
			message = "已重置 Codex 登录。请重新打开 Codex 并登录。"
		case C.KD_EXPORT:
			if err = controller.ExportDiagnostics(firstValue); err != nil {
				err = errors.New("无法保存诊断日志，请选择可写入的位置后重试")
			}
			message = "诊断日志已保存到 " + firstValue
		}
		if err != nil {
			message = err.Error()
			if action == C.KD_CONNECT {
				message = "部分检查未通过，请查看下方「连接检查」。"
				if deviceFailure != "" {
					message = deviceFailure
					var status interface{ HTTPStatus() int }
					if errors.As(err, &status) && (status.HTTPStatus() == http.StatusUnauthorized || status.HTTPStatus() == http.StatusForbidden) {
						message += "。请核对服务器地址和设备密钥后重试。"
					}
				}
			}
		}
		state := current.publishState(false)
		refreshModels := deviceAuthorized && state.Paired && ctx.Err() == nil
		if refreshModels {
			C.kdChangeModelRefreshes(1)
		}
		finishMacOperation(message, err != nil)
		if refreshModels {
			current.refreshModels(ctx)
		}
	}()
}

func finishMacOperation(message string, failed bool) {
	value := C.CString(message)
	defer C.free(unsafe.Pointer(value))
	C.kdFinishOperation(value, cFlag(failed))
}

//export kdMacResumeActions
func kdMacResumeActions() {
	window.actionLifetime, window.stopActions = context.WithCancel(window.lifetime)
}

func setMacProxyMode(ctx context.Context, controller *desktop.Controller, enable bool, mode proxy.Mode) (string, error) {
	var label string
	switch mode {
	case proxy.ModeSystem:
		label = "系统代理"
	case proxy.ModeTUN:
		label = "TUN 虚拟网卡"
	default:
		return "", errors.New("无效的代理模式")
	}
	if enable {
		if err := authorizeDarwinProxyService(ctx); err != nil {
			return "", err
		}
	}
	if err := controller.SetProxyMode(ctx, enable, mode); err != nil {
		return "", err
	}
	if enable {
		return label + "已启用", nil
	}
	return label + "已停用", nil
}

//export kdMacQuit
func kdMacQuit(applyUpdate C.int) {
	current := window
	current.stopActions()
	go func() {
		current.actions.Wait()
		prepared := current.update.takeInstall()
		err := current.closeController()
		if err == nil && applyUpdate != 0 {
			if prepared == nil {
				err = errors.New("更新尚未准备完成，请重新检查更新。")
			} else if installErr := prepared.Install(); installErr != nil {
				err = fmt.Errorf("无法安装更新：%w", installErr)
			}
		}
		if prepared != nil {
			prepared.Discard()
		}
		if err != nil {
			message := C.CString(err.Error())
			defer C.free(unsafe.Pointer(message))
			C.kdFinishTermination(message)
			current.publishState(false)
			return
		}
		current.stop()
		C.kdFinishTermination(nil)
	}()
}
