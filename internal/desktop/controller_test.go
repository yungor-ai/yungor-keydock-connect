package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yungor-ai/yungor-keydock-connect/internal/connect"
	"github.com/yungor-ai/yungor-keydock-connect/internal/diagnostics"
	"github.com/yungor-ai/yungor-keydock-connect/internal/proxy"
)

type fixtureProxy struct {
	mode       proxy.Mode
	tested     string
	refreshed  string
	checks     int
	err        error
	refreshErr error
	checkErr   map[proxy.Mode]error
	startErr   map[proxy.Mode]error
	windowsTUN []string
	stops      int
}

func (p *fixtureProxy) ActiveMode() proxy.Mode          { return p.mode }
func (p *fixtureProxy) CheckMode(mode proxy.Mode) error { return p.checkErr[mode] }
func (p *fixtureProxy) StartMode(_ context.Context, _ string, mode proxy.Mode) error {
	if err := p.CheckMode(mode); err != nil {
		return err
	}
	if p.mode != "" && p.mode != mode {
		return errors.New("active proxy must be stopped before switching modes")
	}
	if err := p.startErr[mode]; err != nil {
		return err
	}
	p.mode = mode
	return nil
}
func (p *fixtureProxy) Stop() error                            { p.stops++; p.mode = ""; return nil }
func (p *fixtureProxy) Test(_ context.Context, s string) error { p.tested = s; return p.err }
func (p *fixtureProxy) Refresh(_ context.Context, s string) error {
	p.refreshed = s
	p.checks++
	return p.refreshErr
}
func (p *fixtureProxy) WindowsTUNSupport() []string { return p.windowsTUN }

var assigned = connect.Profile{
	DeviceName: "合成设备", AccountUsername: "fixture-account", Key: "model-test-key",
	BaseURL: "https://model.example.test/v1", Model: "model-test", ModelSource: connect.ModelSourceServer, SubscriptionURL: "https://ss.example.test/sub/test-private",
}

const address = "https://keydock.example.test"
const enrollmentKey = "device-only-test-secret"

func sealTest(b []byte) ([]byte, error) {
	out := make([]byte, len(b))
	for i, v := range b {
		out[i] = v ^ 0x42
	}
	return out, nil
}

func deviceTest(t *testing.T) (*Controller, *fixtureProxy) {
	t.Helper()
	target := ""
	proxy := &fixtureProxy{}
	ops := Backend{Protect: sealTest, Unprotect: sealTest,
		Fetch: func(ctx context.Context, url, key string) (connect.DeviceConfig, error) {
			if url != address || key != enrollmentKey {
				return connect.DeviceConfig{}, errors.New("bad fixture pairing")
			}
			return connect.DeviceConfig{Profile: assigned}, nil
		},
		TestModel: func(ctx context.Context, p connect.Profile) error {
			if p.Key != assigned.Key {
				t.Fatal("wrong model credential")
			}
			return nil
		},
		Apply: func(_, _, _, model, key string) error {
			if key != assigned.Key {
				t.Fatal("device credential passed to Codex")
			}
			target = model
			return nil
		},
		MatchingModel: func(_, _, _, key string) (string, error) {
			if key != assigned.Key || target == "" {
				return "", errors.New("没有匹配的本机配置")
			}
			return target, nil
		},
		Configured: func(string, string) bool { return target != "" }, Restore: func(string, string) error { target = ""; return nil },
	}
	stateDir := t.TempDir()
	c, err := NewController(t.TempDir(), stateDir, proxy, ops, diagnostics.New(stateDir))
	if err != nil {
		t.Fatal(err)
	}
	return c, proxy
}

func TestNativeEnrollmentLifecycle(t *testing.T) {
	c, p := deviceTest(t)
	var stages []string
	err := c.Connect(context.Background(), address+"/", enrollmentKey, func(v Check) { stages = append(stages, v.Stage+":"+v.Status) })
	want := []string{"device:running", "device:ok", "codex:running", "codex:ok", "model:running", "model:ok", "proxy:running", "proxy:ok"}
	if err != nil || !reflect.DeepEqual(stages, want) {
		t.Fatalf("connect: %v, stages %v", err, stages)
	}
	if p.mode != "" || p.tested != assigned.SubscriptionURL {
		t.Fatal("diagnostics activated system proxy or used wrong subscription")
	}
	state := c.State()
	if !state.Paired || !state.Configured || state.ServerURL != address || state.Device != assigned.DeviceName || state.Account != assigned.AccountUsername {
		t.Fatal("unexpected state")
	}
	info, _ := json.Marshal(state)
	data, err := os.ReadFile(c.devicePath())
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{assigned.Key, assigned.SubscriptionURL, enrollmentKey} {
		if bytes.Contains(info, []byte(secret)) || bytes.Contains(data, []byte(secret)) {
			t.Fatal("credential exposed")
		}
	}
	if bytes.Contains(data, []byte(assigned.AccountUsername)) {
		t.Fatal("account username was saved unencrypted")
	}
	reopened, err := NewController(c.home, c.stateDir, p, c.ops, diagnostics.New(c.stateDir))
	if err != nil {
		t.Fatal(err)
	}
	if reopened.State().Account != assigned.AccountUsername {
		t.Fatal("reopening the saved enrollment lost the account username")
	}
	if err = reopened.Connect(context.Background(), address, "", nil); err != nil {
		t.Fatal(err)
	}
	if err = reopened.Connect(context.Background(), address+"/other", "", nil); err == nil {
		t.Fatal("exported device credential to another base")
	}
	if err = reopened.SetProxyMode(t.Context(), true, proxy.ModeSystem); err != nil || p.mode != proxy.ModeSystem {
		t.Fatal("proxy enable failed")
	}
	if err = reopened.Restore(); err != nil || reopened.State().Configured {
		t.Fatal("restore failed")
	}
	if err = reopened.Close(); err != nil || p.mode != "" {
		t.Fatal("tray exit did not stop proxy")
	}
}

func TestPartialResultsAndRetry(t *testing.T) {
	c, p := deviceTest(t)
	c.ops.TestModel = func(context.Context, connect.Profile) error { return errors.New("网关无响应") }
	seen := map[string]string{}
	if c.Connect(context.Background(), address, enrollmentKey, func(v Check) { seen[v.Stage] = v.Status }) == nil ||
		seen["codex"] != "ok" || seen["model"] != "failed" || seen["proxy"] != "ok" || !c.State().Configured {
		t.Fatal("partial diagnostics hidden")
	}
	prev := c.snapshot()
	c.ops.Fetch = func(context.Context, string, string) (connect.DeviceConfig, error) {
		return connect.DeviceConfig{}, errors.New("未授权")
	}
	if c.Connect(context.Background(), address, "invalid", nil) == nil || c.snapshot() != prev {
		t.Fatal("failed exchange changed existing device")
	}
	c.ops.Fetch = func(context.Context, string, string) (connect.DeviceConfig, error) {
		q := assigned
		q.SubscriptionURL = ""
		return connect.DeviceConfig{Profile: q}, nil
	}
	p.mode = proxy.ModeTUN
	if err := c.Connect(context.Background(), address, enrollmentKey, func(v Check) { seen[v.Stage] = v.Status }); err == nil || seen["proxy"] != "skipped" || p.mode != "" || c.State().Subscription {
		t.Fatal("model-only reassignment failed")
	}
}

func TestProxyFailureOffersClockGuidance(t *testing.T) {
	c, p := deviceTest(t)
	syncHint := "立即同步"
	if runtime.GOOS == "darwin" {
		syncHint = "自动设置日期与时间"
	}
	for _, tc := range []struct {
		name  string
		skew  time.Duration
		err   error
		parts []string
	}{
		{"slow clock in customer report", -31324 * time.Millisecond, errors.New("连接中断"), []string{"慢了 30 秒以上", syncHint}},
		{"fast clock", 85 * time.Second, errors.New("连接中断"), []string{"快了 30 秒以上", syncHint}},
		{"clock difference unconfirmed", 0, errors.New("连接中断"), []string{syncHint, "30 秒"}},
		{"proxy works despite clock difference", -31324 * time.Millisecond, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c.ops.Fetch = func(context.Context, string, string) (connect.DeviceConfig, error) {
				return connect.DeviceConfig{Profile: assigned, ClockSkew: tc.skew}, nil
			}
			p.err = tc.err
			var proxyCheck Check
			err := c.Connect(context.Background(), address, enrollmentKey, func(check Check) {
				if check.Stage == "proxy" {
					proxyCheck = check
				}
			})
			if !errors.Is(err, tc.err) {
				t.Fatalf("unexpected connection error: %v", err)
			}
			if tc.err == nil && (proxyCheck.Status != "ok" || proxyCheck.Hint != "") {
				t.Fatalf("healthy proxy received a trouble hint: %+v", proxyCheck)
			}
			for _, part := range tc.parts {
				if proxyCheck.Status != "failed" || !strings.Contains(proxyCheck.Hint, part) {
					t.Fatalf("expected %q in failed proxy guidance: %+v", part, proxyCheck)
				}
			}
		})
	}
}

func TestExportDiagnosticsAfterProxyFailure(t *testing.T) {
	c, p := deviceTest(t)
	if err := c.Connect(context.Background(), address, enrollmentKey, nil); err != nil {
		t.Fatal(err)
	}
	p.mode = proxy.ModeSystem
	p.err = errors.New("bad upstream at " + assigned.SubscriptionURL)
	if err := c.Connect(context.Background(), address, enrollmentKey, nil); err == nil {
		t.Fatal("expected a failed proxy test")
	}
	p.checkErr = map[proxy.Mode]error{proxy.ModeTUN: os.ErrNotExist}
	if err := c.SetProxyMode(t.Context(), true, proxy.ModeTUN); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected the TUN check to fail, got %v", err)
	}
	p.windowsTUN = []string{
		"当前运行程序：%ProgramFiles%\\KeyDock Connect\\KeyDockConnect.exe",
		"当前进程管理员权限：已提升",
	}
	reopened, err := NewController(c.home, c.stateDir, p, c.ops, diagnostics.New(c.stateDir))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "report.txt")
	if err := reopened.ExportDiagnostics(path); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{assigned.Key, assigned.SubscriptionURL, enrollmentKey, address, assigned.BaseURL, assigned.DeviceName, assigned.AccountUsername, c.home} {
		if bytes.Contains(raw, []byte(private)) {
			t.Fatal("diagnostics include private device data")
		}
	}
	report := string(raw)
	for _, expected := range []string{
		"KeyDock Connect 诊断报告", "最近失败", "近期事件",
		"设备接入：已接入", "Codex 配置：已配置", "代理模式：系统代理", "SS 订阅：已分配",
		"当前进程管理员权限：已提升",
	} {
		if !strings.Contains(report, expected) {
			t.Errorf("diagnostics are missing %q", expected)
		}
	}
	for _, event := range []struct{ stage, detail string }{
		{"[proxy]", "失败"},
		{"[proxy.enable]", "TUN"},
	} {
		found := false
		for _, line := range strings.Split(report, "\n") {
			if strings.Contains(line, event.stage) && strings.Contains(line, event.detail) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("diagnostics are missing the persisted %s event with %q", event.stage, event.detail)
		}
	}
}

func TestProxySwitchKeepsPreviousModeWhenTargetFails(t *testing.T) {
	c, p := deviceTest(t)
	if err := c.Connect(context.Background(), address, enrollmentKey, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.SetProxyMode(t.Context(), true, proxy.ModeSystem); err != nil {
		t.Fatal(err)
	}
	stops := p.stops
	permissionErr := errors.New("TUN permission required")
	p.checkErr = map[proxy.Mode]error{proxy.ModeTUN: permissionErr}
	if err := c.SetProxyMode(t.Context(), true, proxy.ModeTUN); !errors.Is(err, permissionErr) || p.stops != stops || p.mode != proxy.ModeSystem {
		t.Fatalf("preflight failure interrupted the previous mode: stops=%d mode=%q err=%v", p.stops, p.mode, err)
	}
	p.checkErr = nil
	startErr := errors.New("TUN could not start")
	p.startErr = map[proxy.Mode]error{proxy.ModeTUN: startErr}
	if err := c.SetProxyMode(t.Context(), true, proxy.ModeTUN); !errors.Is(err, startErr) || p.stops != stops+1 || p.mode != proxy.ModeSystem {
		t.Fatalf("failed switch did not restore the previous mode: stops=%d mode=%q err=%v", p.stops, p.mode, err)
	}
	p.startErr = nil
	if err := c.SetProxyMode(t.Context(), true, proxy.ModeTUN); err != nil || p.stops != stops+2 || p.mode != proxy.ModeTUN {
		t.Fatalf("switch to TUN failed: stops=%d mode=%q err=%v", p.stops, p.mode, err)
	}
}

func TestSubscriptionRefreshOnlyUsesActiveModeAndEnrollment(t *testing.T) {
	c, p := deviceTest(t)
	ctx := context.Background()
	if err := c.Connect(ctx, address, enrollmentKey, nil); err != nil {
		t.Fatal(err)
	}
	if c.refreshActiveSubscription(ctx) || p.checks != 0 {
		t.Fatal("inactive proxy requested a subscription refresh")
	}
	if err := c.SetProxyMode(t.Context(), true, proxy.ModeTUN); err != nil {
		t.Fatal(err)
	}
	firstUpdatedAt := c.State().SubscriptionUpdatedAt
	if firstUpdatedAt.IsZero() {
		t.Fatal("first successful subscription load did not set an update time")
	}
	p.refreshErr = errors.New("upstream unavailable")
	if !c.refreshActiveSubscription(ctx) || p.refreshed != assigned.SubscriptionURL || p.checks != 1 {
		t.Fatal("did not refresh the current enrollment")
	}
	state := c.State()
	if state.ProxyMode != proxy.ModeTUN || !state.SubscriptionRefreshFailed || state.SubscriptionCheckedAt.IsZero() {
		t.Fatalf("an unsuccessful refresh should leave the active mode on and report its status: %+v", state)
	}
	if !state.SubscriptionUpdatedAt.Equal(firstUpdatedAt) {
		t.Fatal("an unsuccessful refresh replaced the successful update time")
	}
	p.refreshErr = nil
	if !c.refreshActiveSubscription(ctx) || c.State().SubscriptionRefreshFailed {
		t.Fatal("an ordinary successful refresh did not clear the error status")
	}
	updatedAt := c.State().SubscriptionUpdatedAt
	if updatedAt.IsZero() || updatedAt.Before(firstUpdatedAt) {
		t.Fatal("a successful refresh did not save its update time")
	}
	if err := c.SetProxyMode(t.Context(), false, proxy.ModeTUN); err != nil {
		t.Fatal(err)
	}
	if state := c.State(); state.Proxy || !state.SubscriptionCheckedAt.IsZero() || !state.SubscriptionUpdatedAt.Equal(updatedAt) {
		t.Fatalf("mode and refresh state survived stop: %+v", state)
	}
	reopened, err := NewController(c.home, c.stateDir, p, c.ops, diagnostics.New(c.stateDir))
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.Connect(ctx, address, "", nil); err != nil {
		t.Fatal(err)
	}
	if !reopened.State().SubscriptionUpdatedAt.Equal(updatedAt) {
		t.Fatal("the update time was lost after reopening and reconnecting the same subscription")
	}
	reopened.ops.Fetch = func(context.Context, string, string) (connect.DeviceConfig, error) {
		next := assigned
		next.SubscriptionURL = assigned.SubscriptionURL + "/new"
		return connect.DeviceConfig{Profile: next}, nil
	}
	if err := reopened.Connect(ctx, address, "", nil); err != nil {
		t.Fatal(err)
	}
	if !reopened.State().SubscriptionUpdatedAt.IsZero() {
		t.Fatal("the new subscription inherited another subscription's update time")
	}
}

func TestUnpairedV1ProfileAndApplyFailure(t *testing.T) {
	c, p := deviceTest(t)
	legacy := assigned
	legacy.AccountUsername = ""
	b, _ := json.Marshal(legacy)
	raw, _ := sealTest(b)
	if err := os.WriteFile(filepath.Join(c.stateDir, "device.bin"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	old, err := NewController(c.home, c.stateDir, p, c.ops, diagnostics.New(c.stateDir))
	if err != nil {
		t.Fatal(err)
	}
	if old.State().Device != assigned.DeviceName || old.State().Paired || old.State().Account != "" {
		t.Fatal("legacy profile not recognized")
	}
	old.ops.Apply = func(string, string, string, string, string) error { return errors.New("配置冲突") }
	seen := map[string]string{}
	err = old.Connect(context.Background(), address, enrollmentKey, func(v Check) { seen[v.Stage] = v.Status })
	if err == nil || seen["codex"] != "failed" || seen["model"] != "skipped" || seen["proxy"] != "ok" {
		t.Fatal("local config error hidden")
	}
}

func TestResyncExistingEnrollmentFillsAccountUsername(t *testing.T) {
	c, p := deviceTest(t)
	legacy := assigned
	legacy.AccountUsername = "kd_" + strings.Repeat("a", 48)
	if err := c.saveEnrollment(enrollment{Profile: legacy, ServerURL: address, DeviceKey: enrollmentKey}); err != nil {
		t.Fatal(err)
	}
	reopened, err := NewController(c.home, c.stateDir, p, c.ops, diagnostics.New(c.stateDir))
	if err != nil {
		t.Fatal(err)
	}
	if state := reopened.State(); !state.Paired || state.Device != assigned.DeviceName || state.Account != "" {
		t.Fatal("older enrollment did not load with its saved device")
	}
	if err := reopened.Connect(t.Context(), address, "", nil); err != nil {
		t.Fatal(err)
	}
	if reopened.State().Account != assigned.AccountUsername {
		t.Fatal("syncing the saved enrollment did not pick up the account username")
	}
}

func TestSavedAccountMetadataDoesNotDisplayCredentials(t *testing.T) {
	for _, tc := range []struct{ name, account string }{
		{"device key", enrollmentKey},
		{"model key", "User " + assigned.Key},
		{"subscription URL", assigned.SubscriptionURL},
		{"other KeyDock device key", "kdc1_" + strings.Repeat("a", 54)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, p := deviceTest(t)
			profile := assigned
			profile.AccountUsername = tc.account
			if err := c.saveEnrollment(enrollment{Profile: profile, ServerURL: address, DeviceKey: enrollmentKey}); err != nil {
				t.Fatal(err)
			}
			reopened, err := NewController(c.home, c.stateDir, p, c.ops, diagnostics.New(c.stateDir))
			if err != nil {
				t.Fatal(err)
			}
			if state := reopened.State(); !state.Paired || state.Device != assigned.DeviceName || state.Account != "" {
				t.Fatal("unsafe saved account metadata interrupted pairing or reached the UI")
			}
		})
	}
}

func TestRecheckAccessUsesSavedDeviceWithoutChangingSetup(t *testing.T) {
	c, p := deviceTest(t)
	if err := c.Connect(t.Context(), address, enrollmentKey, nil); err != nil {
		t.Fatal(err)
	}
	// Reopen to exercise the same saved pairing used on a fresh app launch.
	c, err := NewController(c.home, c.stateDir, p, c.ops, diagnostics.New(c.stateDir))
	if err != nil {
		t.Fatal(err)
	}
	before := c.snapshot()
	p.mode = proxy.ModeSystem
	p.tested = ""
	latest := assigned
	latest.AccountUsername = "renamed-fixture-account"
	latest.SubscriptionURL += "/new"
	fetches := 0
	c.ops.Fetch = func(_ context.Context, server, key string) (connect.DeviceConfig, error) {
		fetches++
		if server != address || key != enrollmentKey {
			t.Fatal("recheck used the wrong saved pairing")
		}
		return connect.DeviceConfig{Profile: latest}, nil
	}
	c.ops.Protect = func([]byte) ([]byte, error) { t.Fatal("recheck rewrote the saved pairing"); return nil, nil }
	c.ops.Apply = func(string, string, string, string, string) error { t.Fatal("recheck wrote Codex config"); return nil }
	modelCalls := 0
	c.ops.TestModel = func(_ context.Context, p connect.Profile) error {
		modelCalls++
		expected := latest
		expected.Model = assigned.Model
		if p != expected {
			t.Fatal("model probe ignored the current authorization")
		}
		return nil
	}
	var stages []string
	err = c.RecheckAccess(t.Context(), func(v Check) { stages = append(stages, v.Stage+":"+v.Status) })
	want := []string{"device:running", "device:ok", "codex:running", "codex:ok", "model:running", "model:ok", "proxy:running", "proxy:ok"}
	if err != nil || !reflect.DeepEqual(stages, want) || fetches != 1 || modelCalls != 1 || p.tested != latest.SubscriptionURL {
		t.Fatalf("recheck returned %v, stages %v, authorization requests %d, model requests %d", err, stages, fetches, modelCalls)
	}
	if c.snapshot() != before || p.mode != proxy.ModeSystem || p.stops != 0 || p.checks != 0 {
		t.Fatal("recheck changed the saved pairing or running proxy")
	}
	select {
	case <-c.networkChanged:
		t.Fatal("recheck triggered Google and egress checks")
	default:
	}

	latest.Model += "-changed"
	modelCalls = 0
	p.tested = ""
	stages = nil
	err = c.RecheckAccess(t.Context(), func(v Check) { stages = append(stages, v.Stage+":"+v.Status) })
	if err != nil || !reflect.DeepEqual(stages, want) || modelCalls != 1 || p.tested != latest.SubscriptionURL || c.snapshot() != before {
		t.Fatalf("remote model change was not diagnosed independently: err=%v, stages=%v, model requests=%d", err, stages, modelCalls)
	}
}

func TestRecheckAccessRequiresCurrentAuthorization(t *testing.T) {
	c, p := deviceTest(t)
	ctx := t.Context()
	c.ops.TestModel = func(context.Context, connect.Profile) error {
		t.Fatal("made an unauthorized model request")
		return nil
	}
	var stages []string
	report := func(v Check) { stages = append(stages, v.Stage+":"+v.Status) }
	want := []string{"device:running", "device:failed", "codex:skipped", "model:skipped", "proxy:skipped"}
	denied := errors.New("device authorization revoked")
	fetches := 0
	c.ops.Fetch = func(context.Context, string, string) (connect.DeviceConfig, error) {
		fetches++
		return connect.DeviceConfig{}, denied
	}
	if err := c.RecheckAccess(ctx, report); err == nil || !reflect.DeepEqual(stages, want) || fetches != 0 || p.tested != "" {
		t.Fatalf("unpaired recheck: err=%v, stages=%v, fetches=%d", err, stages, fetches)
	}

	prior := enrollment{Profile: assigned, DeviceKey: enrollmentKey, ServerURL: address}
	if err := c.persist(prior); err != nil {
		t.Fatal(err)
	}
	stages = nil
	if err := c.RecheckAccess(ctx, report); !errors.Is(err, denied) || !reflect.DeepEqual(stages, want) || fetches != 1 || p.tested != "" || c.snapshot() != prior {
		t.Fatalf("revoked recheck: err=%v, stages=%v, fetches=%d", err, stages, fetches)
	}
}

func TestConnectDoesNotReuseCredentialWithoutSavedAddress(t *testing.T) {
	c, _ := deviceTest(t)
	if err := c.persist(enrollment{Profile: assigned, DeviceKey: enrollmentKey}); err != nil {
		t.Fatal(err)
	}
	c.ops.Fetch = func(context.Context, string, string) (connect.DeviceConfig, error) {
		t.Fatal("attempted to reuse a credential without its server address")
		return connect.DeviceConfig{}, nil
	}
	var stages []string
	err := c.Connect(t.Context(), "", " ", func(v Check) { stages = append(stages, v.Stage+":"+v.Status) })
	if err == nil || !reflect.DeepEqual(stages, []string{"device:running", "device:failed"}) {
		t.Fatalf("blank credential and missing server: err=%v stages=%v", err, stages)
	}
}

type waitingTUNProxy struct {
	*fixtureProxy
	started  chan struct{}
	testDone <-chan struct{}
}

func (p *waitingTUNProxy) StartMode(ctx context.Context, url string, mode proxy.Mode) error {
	if mode != proxy.ModeTUN {
		return p.fixtureProxy.StartMode(ctx, url, mode)
	}
	close(p.started)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.testDone:
		return errors.New("test ended before proxy start was canceled")
	}
}

func TestQuitCancelsPendingProxySwitch(t *testing.T) {
	c, p := deviceTest(t)
	if err := c.Connect(t.Context(), address, enrollmentKey, nil); err != nil {
		t.Fatal(err)
	}
	p.mode = proxy.ModeSystem
	waiting := &waitingTUNProxy{fixtureProxy: p, started: make(chan struct{}), testDone: t.Context().Done()}
	c.proxy = waiting
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.SetProxyMode(ctx, true, proxy.ModeTUN) }()
	select {
	case <-waiting.started:
	case <-time.After(5 * time.Second):
		t.Fatal("TUN startup did not begin")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || p.mode != "" {
			t.Fatalf("shutdown restarted a proxy or hid cancellation: mode=%q, err=%v", p.mode, err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("TUN startup did not honor the window action cancellation")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSystemStateKeepsRestoreAvailableWithoutBackup(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		restorable   bool
	}{
		{name: "KeyDock config", config: "model_provider = 'keydock-connect'\nmodel = 'existing-model'\n", restorable: true},
		{name: "unrelated config", config: "model_provider = 'openai'\nmodel = 'existing-model'\n"},
		{name: "fresh install"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			stateDir := filepath.Join(t.TempDir(), "missing-state")
			if tc.config != "" {
				if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(tc.config), 0600); err != nil {
					t.Fatal(err)
				}
			}
			c, err := NewController(home, stateDir, &fixtureProxy{}, SystemBackend(stateDir), nil)
			if err != nil {
				t.Fatal(err)
			}
			state := c.State()
			if state.Configured || state.Restorable != tc.restorable {
				t.Fatalf("configured=%v, restorable=%v, want configured=false, restorable=%v", state.Configured, state.Restorable, tc.restorable)
			}
			if _, err := os.Stat(stateDir); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("reading the status unexpectedly created the state directory: %v", err)
			}
		})
	}
}

// A combined single-pass backend read must yield the same state as the
// separate MatchingModel and Configured calls it replaces.
func TestStateUsesTheCombinedBackendRead(t *testing.T) {
	c, _ := deviceTest(t)
	if err := c.Connect(t.Context(), address, enrollmentKey, nil); err != nil {
		t.Fatal(err)
	}
	fallback := c.State()
	combinedCalls := 0
	c.ops.State = func(_, _, base, key string) (string, bool, error) {
		combinedCalls++
		if key != assigned.Key {
			return "", false, errors.New("没有匹配的本机配置")
		}
		return fallback.Model, fallback.Restorable, nil
	}
	combined := c.State()
	if combinedCalls == 0 || !reflect.DeepEqual(combined, fallback) {
		t.Fatalf("combined read diverged after %d call(s):\n%+v\nvs\n%+v", combinedCalls, combined, fallback)
	}
}

func TestResetCodexLoginIsExplicitAndKeepsEnrollment(t *testing.T) {
	c, p := deviceTest(t)
	calls := 0
	c.ops.ResetLogin = func(ctx context.Context, home, dir string) error {
		if home != c.CodexHome() || dir != c.stateDir {
			t.Fatal("target differs from confirmation")
		}
		calls++
		return c.ops.Restore(home, dir)
	}
	if err := c.Connect(t.Context(), address, enrollmentKey, nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Restore(); err != nil || calls != 0 {
		t.Fatal("restore performed a login reset")
	}
	if err := c.Connect(t.Context(), address, "", nil); err != nil {
		t.Fatal(err)
	}
	p.mode = proxy.ModeSystem
	c.ops.ListModels = func(context.Context, connect.Profile) ([]connect.Model, error) {
		return []connect.Model{{ID: "fixture-model"}}, nil
	}
	if err := c.RefreshModels(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := c.State()
	if len(before.ModelChecks) != 1 {
		t.Fatal("missing fixture model")
	}
	enrollment, err := os.ReadFile(c.devicePath())
	if err != nil {
		t.Fatal(err)
	}
	c.operation.Lock()
	err = c.ResetCodexLogin(t.Context())
	c.operation.Unlock()
	if !errors.Is(err, errBusy) || calls != 0 {
		t.Fatal("reset while busy")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := c.ResetCodexLogin(ctx); !errors.Is(err, context.Canceled) || calls != 0 {
		t.Fatal("reset after cancellation")
	}
	if err := c.ResetCodexLogin(t.Context()); err != nil {
		t.Fatal(err)
	}
	after := c.State()
	if calls != 1 || after.Configured || after.Restorable || !after.Paired || !after.Subscription || after.ProxyMode != proxy.ModeSystem || p.stops != 0 ||
		len(after.ModelChecks) != 0 || after.ModelEnrollment == before.ModelEnrollment {
		t.Fatal("stale status or changed device or proxy")
	}
	if data, err := os.ReadFile(c.devicePath()); err != nil || !bytes.Equal(enrollment, data) {
		t.Fatal("changed device record")
	}
	if err := c.ResetCodexLogin(t.Context()); err != nil || calls != 2 {
		t.Fatal("reset unavailable without a baseline")
	}
	if err := c.Connect(t.Context(), address, "", nil); err != nil || !c.State().Configured {
		t.Fatal("could not reconnect with saved enrollment")
	}
}
