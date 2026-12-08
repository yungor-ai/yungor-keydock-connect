package desktop

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"time"
)

type ModelCheck struct {
	Model, Status, Message string
	CheckedAt              time.Time
}

func modelChoices(assigned, current string, catalog []string) []string {
	var choices []string
	if assigned != "" {
		choices = append(choices, assigned)
	}
	if current != "" && current != assigned {
		choices = append(choices, current)
	}
	return append(choices, slices.DeleteFunc(catalog, func(model string) bool {
		return model == assigned || model == current
	})...)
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
				check := c.modelChecks[model]
				if check == nil {
					check = &ModelCheck{Model: model, Status: "pending"}
				}
				checks[model] = check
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
		check := c.modelChecks[model]
		if check == c.modelChecking {
			checks = append(checks, ModelCheck{Model: model, Status: "running"})
		} else {
			checks = append(checks, *check)
		}
	}
	return checks
}

// CheckModels tests the registered gateway's advertised models sequentially.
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
		checks = append(checks, c.modelChecks[model])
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
		case http.StatusBadRequest:
			return "failed", "网关拒绝文本检测（HTTP 400）"
		case http.StatusNotFound:
			return "failed", "网关未找到模型或接口（HTTP 404）"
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
	return "failed", "模型调用失败或未返回完整文本"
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
	p := c.snapshot()
	if p.ServerURL == "" || p.DeviceKey == "" {
		return errors.New("请先完成设备接入")
	}
	return c.ops.SetModel(c.home, c.stateDir, p.BaseURL, model, p.Key)
}
