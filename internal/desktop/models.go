package desktop

import (
	"context"
	"errors"
	"slices"
)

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
		}
	}
	return err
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
