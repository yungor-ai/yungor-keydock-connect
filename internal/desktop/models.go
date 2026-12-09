package desktop

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/yungor-ai/yungor-keydock-connect/internal/connect"
)

type ModelCheck struct {
	Model, Status, Message string
	CheckedAt              time.Time
	Text                   connect.TextCapability
	CodexHidden            bool
}

const modelCheckSkipped = "skipped"

func (check ModelCheck) eligible() bool {
	return !check.CodexHidden && check.Text != connect.TextUnsupported
}

func (check ModelCheck) testable() bool {
	return check.eligible() && check.Status != modelCheckSkipped
}

func knownImageModel(id string) bool {
	// Gateways may qualify a model ID with a provider namespace.
	name := strings.ToLower(id[strings.LastIndexByte(id, '/')+1:])
	for _, family := range []string{"gpt-image", "chatgpt-image", "dall-e"} {
		if name == family || strings.HasPrefix(name, family+"-") {
			return true
		}
	}
	return false
}

type ModelOption struct {
	ID, Label string
}

func defaultModelLabel(source connect.ModelSource) string {
	switch source {
	case connect.ModelSourceServer:
		return "管理员默认"
	case connect.ModelSourceFallback:
		return "客户端兼容默认"
	default:
		return "默认来源未记录"
	}
}

func modelChoices(profile connect.Profile, current string, checks []ModelCheck) []ModelOption {
	var choices []ModelOption
	add := func(check ModelCheck) {
		if check.Model == "" || !check.eligible() {
			return
		}
		var details []string
		if check.Model == profile.Model {
			details = append(details, defaultModelLabel(profile.ModelSource))
		}
		if check.Text == connect.TextUnknown && check.Status != "ok" {
			details = append(details, "文本能力待验证")
		}
		label := check.Model
		if len(details) != 0 {
			label += "（" + strings.Join(details, "，") + "）"
		}
		choices = append(choices, ModelOption{ID: check.Model, Label: label})
	}
	find := func(id string) ModelCheck {
		for _, check := range checks {
			if check.Model == id {
				return check
			}
		}
		return ModelCheck{Model: id}
	}
	add(find(profile.Model))
	if current != profile.Model {
		add(find(current))
	}
	for _, check := range checks {
		if check.Model != profile.Model && check.Model != current {
			add(check)
		}
	}
	return choices
}

// RefreshModels loads suggestions independently of access checks or local saves.
// A failed refresh retains the most recently loaded list for the same enrollment.
func (c *Controller) RefreshModels(ctx context.Context) error {
	c.mu.Lock()
	p := c.device
	if p.ServerURL == "" || p.DeviceKey == "" {
		c.mu.Unlock()
		return errors.New("请先完成设备接入")
	}
	c.modelCatalogRequest++
	request := c.modelCatalogRequest
	c.mu.Unlock()

	models, err := c.ops.ListModels(ctx, p.Profile)
	c.mu.Lock()
	defer c.mu.Unlock()
	if request == c.modelCatalogRequest && ctx.Err() == nil {
		if err != nil {
			c.modelCatalogError = err.Error()
		} else {
			c.modelCatalog, c.modelCatalogError = models, ""
			checks := make(map[string]*ModelCheck, len(models))
			for _, model := range models {
				check := c.modelChecks[model.ID]
				if check == nil || check.Text != model.Text || check.CodexHidden != model.CodexHidden {
					check = &ModelCheck{Model: model.ID, Text: model.Text, CodexHidden: model.CodexHidden, Status: "pending"}
					switch {
					case model.Text == connect.TextUnsupported:
						check.Status, check.Message = "unsupported", "网关声明该模型不支持 Responses 文本调用，已跳过检测"
					case model.CodexHidden:
						check.Status, check.Message = "hidden", "网关将该模型从 Codex 模型选择中隐藏，已跳过检测"
					case model.Text == connect.TextUnknown && knownImageModel(model.ID):
						check.Status, check.Message = modelCheckSkipped, "生图模型不适用文本检测"
					}
				}
				checks[model.ID] = check
			}
			c.modelChecks = checks
		}
	}
	return err
}

// modelCheckSnapshot copies model results in gateway catalog order with c.mu held.
func (c *Controller) modelCheckSnapshot() []ModelCheck {
	if len(c.modelCatalog) == 0 {
		return nil
	}
	checks := make([]ModelCheck, 0, len(c.modelCatalog))
	for _, model := range c.modelCatalog {
		check := c.modelChecks[model.ID]
		if check == c.modelChecking {
			checks = append(checks, ModelCheck{Model: model.ID, Text: check.Text, Status: "running"})
		} else {
			checks = append(checks, *check)
		}
	}
	return checks
}

// CheckModels sequentially probes models eligible for text detection.
// A catalog refresh may preserve unchanged rows while an enrollment change stops the batch.
func (c *Controller) CheckModels(ctx context.Context, report func()) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	p := c.device
	if p.ServerURL == "" || p.DeviceKey == "" {
		c.mu.Unlock()
		return errors.New("请先完成设备接入")
	}
	if c.cancelModelChecks != nil {
		c.mu.Unlock()
		return errors.New("模型检测已在进行中")
	}
	if len(c.modelCatalog) == 0 {
		c.mu.Unlock()
		return errors.New("请先刷新网关模型列表")
	}
	checks := make([]*ModelCheck, 0, len(c.modelCatalog))
	for _, model := range c.modelCatalog {
		if check := c.modelChecks[model.ID]; check.testable() {
			checks = append(checks, check)
		}
	}
	if len(checks) == 0 {
		c.mu.Unlock()
		return errors.New("网关列表中没有可进行文本检测的模型")
	}
	enrollment := c.modelEnrollment
	ctx, cancel := context.WithCancel(ctx)
	c.cancelModelChecks = cancel
	c.mu.Unlock()

	notify := func() {
		if report != nil {
			report()
		}
	}
	defer func() {
		cancel()
		c.mu.Lock()
		if c.modelEnrollment == enrollment {
			c.cancelModelChecks, c.modelChecking = nil, nil
		}
		c.mu.Unlock()
		notify()
	}()
	notify()

	for _, check := range checks {
		if err := ctx.Err(); err != nil {
			return err
		}
		c.mu.Lock()
		// A removed model gets a new result entry if it is advertised again.
		if c.modelChecks[check.Model] != check {
			c.mu.Unlock()
			continue
		}
		c.modelChecking = check
		c.mu.Unlock()
		notify()

		if err := ctx.Err(); err != nil {
			return err
		}
		p.Model = check.Model
		status, message := modelCheckResult(c.ops.TestModel(ctx, p.Profile))
		c.mu.Lock()
		if ctx.Err() == nil && c.modelChecks[check.Model] == check {
			check.Status, check.Message, check.CheckedAt = status, message, time.Now()
		}
		if c.modelChecking == check {
			c.modelChecking = nil
		}
		c.mu.Unlock()
		notify()
	}
	return ctx.Err()
}

func modelCheckResult(err error) (status, message string) {
	if err == nil {
		return "ok", "已收到完整的文本回复"
	}
	var response interface{ HTTPStatus() int }
	if errors.As(err, &response) {
		code := response.HTTPStatus()
		switch code {
		case http.StatusUnauthorized:
			return "limited", "模型访问授权无效（HTTP 401）"
		case http.StatusForbidden:
			return "limited", "当前设备无调用权限（HTTP 403）"
		case http.StatusTooManyRequests:
			return "limited", "网关限流或额度受限（HTTP 429）"
		case http.StatusBadRequest, http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusUnprocessableEntity:
			return "undetermined", fmt.Sprintf("网关拒绝本次文本检测，无法确认 Responses 文本能力（HTTP %d）", code)
		}
		if code >= 100 && code <= 599 {
			return "failed", fmt.Sprintf("网关返回 HTTP %d", code)
		}
	}
	var networkError net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &networkError) && networkError.Timeout()) {
		return "failed", "模型调用超时"
	}
	var requestError *url.Error
	if errors.As(err, &requestError) {
		return "failed", "无法连接模型网关，请检查网络和 TLS 证书"
	}
	if errors.Is(err, connect.ErrNoCompletion) {
		return "undetermined", "本次检测未收到完整文本，无法确认 Responses 文本能力"
	}
	return "failed", "本次模型文本检测失败"
}

// SelectModel saves a local preference using the active enrollment. Model
// listing and generation are intentionally independent of this write.
func (c *Controller) SelectModel(ctx context.Context, model string) error {
	if !c.operation.TryLock() {
		return errBusy
	}
	defer c.operation.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	p := c.device
	if p.ServerURL == "" || p.DeviceKey == "" {
		return errors.New("请先完成设备接入")
	}
	if check := c.modelChecks[model]; check != nil && !check.eligible() {
		return errors.New("此模型已被网关排除在 Codex 默认选项之外")
	}
	return c.ops.SetModel(c.home, c.stateDir, p.BaseURL, model, p.Key)
}
