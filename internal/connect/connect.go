// Package connect talks only to the employee's chosen KeyDock and model endpoints.
package connect

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Profile holds the personal materials assigned by the server. Its JSON field names
// must also remain compatible with the v0.1 Windows DPAPI device record.
type Profile struct {
	DeviceName, BaseURL, Key, Model, SubscriptionURL string
	AccountUsername                                  string      `json:",omitempty"`
	ModelSource                                      ModelSource `json:"model_source,omitempty"`
}

// Older KeyDock servers used the generated kd_ username as the account label.
// The longer kd_ form and kdc1_ form are model and device credentials.
var opaqueAccountLabel = regexp.MustCompile(`^kd_[0-9a-f]{48}$|kd_[0-9a-f]{64}|kdc1_[A-Za-z0-9_-]{54}`)

// AccountDisplayName also vets values loaded from existing encrypted records.
func (p Profile) AccountDisplayName(deviceKey string) string {
	label := p.AccountUsername
	if !valid(label, 254) || opaqueAccountLabel.MatchString(label) {
		return ""
	}
	for _, secret := range []string{deviceKey, p.Key, p.SubscriptionURL} {
		if secret != "" && strings.Contains(label, secret) {
			return ""
		}
	}
	return label
}

// DeviceConfig pairs the assigned profile with transient connection observations.
type DeviceConfig struct {
	Profile
	// ClockSkew has the sign of the local clock minus the KeyDock reference.
	// Zero means the request did not establish a difference greater than 30 seconds.
	ClockSkew time.Duration `json:"-"`
}

type Client struct{ HTTP *http.Client }

const defaultModel = "gpt-6.2-sol"

type ModelSource string

const (
	ModelSourceServer   ModelSource = "server"
	ModelSourceFallback ModelSource = "fallback"
)

func valid(value string, max int) bool {
	return value != "" && strings.TrimSpace(value) == value && len(value) <= max && utf8.ValidString(value) && strings.IndexFunc(value, unicode.IsControl) < 0
}
func token(key string) bool {
	if !valid(key, 4096) {
		return false
	}
	for _, r := range key {
		if r < '!' || r > '~' {
			return false
		}
	}
	return true
}
func endpoint(raw string, allowQuery bool) (*url.URL, error) {
	u, err := url.Parse(raw)
	if !valid(raw, 8192) || err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		strings.ContainsAny(raw, "#\\") || (!allowQuery && (u.RawQuery != "" || u.ForceQuery)) {
		return nil, &diagnosticError{class: "invalid_server_url", message: "请输入有效的 HTTPS 服务地址"}
	}
	return u, nil
}

// ServerURL validates a KeyDock service base URL for device and public requests.
func ServerURL(raw string) (*url.URL, error) { return endpoint(raw, false) }

type responseStatus struct {
	code    int
	message string
}

func (s responseStatus) HTTPStatus() int { return s.code }

func (s responseStatus) Error() string {
	if s.message != "" {
		return s.message
	}
	if s.code == http.StatusUnauthorized || s.code == http.StatusForbidden {
		return fmt.Sprintf("服务拒绝了当前密钥（HTTP %d）", s.code)
	}
	return fmt.Sprintf("服务返回 HTTP %d", s.code)
}

type connectionError struct{ cause error }

func (e connectionError) Error() string {
	return "无法连接服务，请检查服务地址、网络和 TLS 证书"
}
func (e connectionError) Unwrap() error { return e.cause }

// The outer message is safe to display. Diagnostics inspect only the fixed
// class and typed causes, without including any underlying error text.
type diagnosticError struct {
	class   string
	message string
	cause   error
}

func (e *diagnosticError) Error() string           { return e.message }
func (e *diagnosticError) DiagnosticClass() string { return e.class }
func (e *diagnosticError) Unwrap() error           { return e.cause }

// Copy the supplied client so redirect policy cannot transfer a credential to
// another origin or resend it at a different path on the same origin.
func (c Client) post(ctx context.Context, destination *url.URL, key string, body []byte) (*http.Response, error) {
	return c.request(ctx, http.MethodPost, destination, key, bytes.NewReader(body))
}

func (c Client) request(ctx context.Context, method string, destination *url.URL, key string, body io.Reader) (*http.Response, error) {
	client := http.Client{}
	if c.HTTP != nil {
		client = *c.HTTP
	}
	client.Jar = nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, err := http.NewRequestWithContext(ctx, method, destination.String(), body)
	if err != nil {
		return nil, errors.New("无法构建服务请求")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, connectionError{err}
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, responseStatus{code: resp.StatusCode}
	}
	return resp, nil
}
func readLimited(r io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, limit+1))
	const message = "服务响应无效或超出大小限制"
	switch {
	case err != nil:
		return nil, &diagnosticError{class: "response_read_failed", message: message, cause: err}
	case int64(len(data)) > limit:
		return nil, &diagnosticError{class: "response_too_large", message: message}
	case !utf8.Valid(data):
		return nil, &diagnosticError{class: "invalid_response_encoding", message: message}
	}
	return data, nil
}

func (c Client) Fetch(ctx context.Context, serverURL, deviceKey string) (DeviceConfig, error) {
	var config DeviceConfig
	u, err := ServerURL(serverURL)
	if err != nil {
		return config, err
	}
	if !token(deviceKey) {
		return config, &diagnosticError{class: "invalid_device_key", message: "设备密钥格式无效"}
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	sent := time.Now()
	resp, err := c.post(ctx, u.JoinPath("api/connect/v1/device"), deviceKey, []byte("{}"))
	received := time.Now()
	if err != nil {
		if status, ok := err.(responseStatus); ok {
			switch status.code {
			case http.StatusNotFound:
				status.message = "未找到设备接入接口（HTTP 404），请核对 KeyDock 地址和服务端版本"
			case http.StatusConflict:
				status.message = "设备配置尚未就绪（HTTP 409），请管理员核对默认模型、个人 Key 和 SS 订阅"
			case http.StatusTooManyRequests:
				status.message = "设备连接过于频繁（HTTP 429），请稍后重试"
			}
			err = status
		}
		return config, err
	}
	defer resp.Body.Close()
	data, err := readLimited(resp.Body, 64<<10)
	if err != nil {
		return config, err
	}
	var d struct {
		Schema       int             `json:"schema_version"`
		Device       string          `json:"device_name"`
		Account      json.RawMessage `json:"account_username"`
		Base         string          `json:"api_base_url"`
		Key          string          `json:"api_key"`
		Model        string          `json:"model"`
		Subscription json.RawMessage `json:"subscription_url"`
	}
	invalid := &diagnosticError{class: "invalid_device_config", message: "KeyDock 返回的设备配置不完整或格式不受支持"}
	if json.Unmarshal(data, &d) != nil || d.Schema != 1 || !valid(d.Device, 1024) || !token(d.Key) || d.Key == deviceKey || len(d.Subscription) == 0 {
		return config, invalid
	}
	source := ModelSourceServer
	if d.Model == "" {
		d.Model, source = defaultModel, ModelSourceFallback
	}
	if !valid(d.Model, 200) {
		return config, invalid
	}
	if _, err = endpoint(d.Base, false); err != nil {
		return config, invalid
	}
	var sub string
	// An explicitly empty or null subscription means this device has model access only.
	if json.Unmarshal(d.Subscription, &sub) != nil {
		return config, invalid
	}
	if sub != "" {
		if _, err = endpoint(sub, true); err != nil {
			return config, invalid
		}
	}
	// Missing or malformed display metadata is optional.
	var account string
	_ = json.Unmarshal(d.Account, &account)
	config.Profile = Profile{DeviceName: d.Device, AccountUsername: account, BaseURL: d.Base, Key: d.Key, Model: d.Model, ModelSource: source, SubscriptionURL: sub}
	config.AccountUsername = config.AccountDisplayName(deviceKey)
	if resp.TLS != nil {
		config.ClockSkew = keyDockClockSkew(resp.Header.Values("Date"), sent, received, received.Sub(sent))
	}
	return config, nil
}
