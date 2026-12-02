//go:build windows

package main

import (
	"context"
	"slices"

	"github.com/yungor-ai/yungor-keydock-connect/internal/desktop"
)

func (ui *nativeWindow) renderModelChoices(previous desktop.State) {
	ui.setControlVisible(ui.modelControls, ui.state.Paired)
	selected := ui.state.Model
	sameDevice := previous.Paired && ui.state.Paired && previous.ModelEnrollment == ui.state.ModelEnrollment
	if sameDevice && previous.Model == selected {
		if choice := ui.selectedModel(); choice != "" {
			selected = choice
		}
	}
	if !sameDevice {
		ui.setNotice(ui.modelNotice, "", ui.colors.muted)
	}

	placeholder := "选择模型"
	switch {
	case !ui.state.Paired:
		placeholder = "请先接入设备"
	case len(ui.state.ModelOptions) == 0:
		placeholder = "暂无可选模型"
	}
	labels := []string{placeholder}
	ui.shownModels = []string{""}
	for _, model := range ui.state.ModelOptions {
		label := model
		if model == ui.state.AssignedModel {
			label += "（管理员默认）"
		}
		labels = append(labels, label)
		ui.shownModels = append(ui.shownModels, model)
	}
	if selected != "" && selected != ui.state.Model && !slices.Contains(ui.shownModels, selected) {
		labels = append(labels, selected+"（待保存）")
		ui.shownModels = append(ui.shownModels, selected)
	}
	index := slices.Index(ui.shownModels, selected)
	if index <= 0 {
		index = max(0, slices.Index(ui.shownModels, ui.state.Model))
	}
	if oldLabels, _ := ui.modelChoices.Model().([]string); !slices.Equal(oldLabels, labels) {
		if err := ui.modelChoices.SetModel(labels); err != nil {
			ui.shownModels = nil
			ui.setNotice(ui.modelNotice, "无法显示模型列表，请刷新后重试。", ui.colors.danger)
			return
		}
	}
	ui.modelChoices.SetCurrentIndex(index)
	ui.renderModelSummary()
}

func (ui *nativeWindow) renderModelSummary() {
	if !ui.state.Paired {
		ui.setNotice(ui.modelSummary, "", ui.colors.muted)
		return
	}
	summary := "尚未检测到可用的本机模型"
	if ui.state.Configured && ui.state.Model != "" {
		summary = "本机当前 " + ui.state.Model
	}
	if ui.state.AssignedModel != "" {
		summary += "　·　管理员默认 " + ui.state.AssignedModel
	}
	switch {
	case ui.modelListCancel != nil:
		summary += "\n正在加载网关模型列表…"
	case ui.state.ModelOptionsError != "":
		summary += "\n" + ui.state.ModelOptionsError
	}
	ui.setNotice(ui.modelSummary, summary, ui.colors.muted)
}

func (ui *nativeWindow) selectedModel() string {
	index := ui.modelChoices.CurrentIndex()
	if index < 0 || index >= len(ui.shownModels) {
		return ""
	}
	return ui.shownModels[index]
}

func (ui *nativeWindow) enableModelControls() {
	idle := ui.cancel == nil && !ui.quitting && ui.state.Paired
	canSelect := idle && len(ui.shownModels) > 1
	ui.modelChoices.SetEnabled(canSelect)
	ui.reloadModels.SetEnabled(idle && ui.modelListCancel == nil)
	model := ui.selectedModel()
	ui.saveModel.SetEnabled(canSelect && model != "")
}

func (ui *nativeWindow) refreshModelOptions() {
	if !ui.state.Paired || ui.quitting || ui.lifetime == nil {
		return
	}
	if ui.modelListCancel != nil {
		ui.modelListCancel()
	}
	ctx, cancel := context.WithCancel(ui.lifetime)
	ui.modelListCancel = cancel
	ui.enableModelControls()
	ui.renderModelSummary()
	go func() {
		ui.controller.RefreshModels(ctx)
		if ctx.Err() != nil {
			return
		}
		ui.app.Synchronize(func() {
			if ctx.Err() == nil && !ui.quitting {
				ui.modelListCancel = nil
				cancel()
				ui.refresh()
			}
		})
	}()
}

func (ui *nativeWindow) selectModel() {
	model := ui.selectedModel()
	if model == "" || !ui.saveModel.Enabled() {
		return
	}
	changed := !ui.state.Configured || model != ui.state.Model
	ui.runTask(ui.modelNotice, "正在保存本机 Codex 配置…", func(ctx context.Context) error {
		return ui.controller.SelectModel(ctx, model)
	}, func(err error) {
		if err != nil {
			ui.results["codex"] = desktop.Check{Stage: "codex", Status: "failed", Message: err.Error()}
			ui.renderChecks()
			ui.setNotice(ui.modelNotice, "模型保存失败。"+err.Error(), ui.colors.danger)
			return
		}
		ui.results["codex"] = desktop.Check{Stage: "codex", Status: "ok", Message: "已保存本机默认模型 " + model}
		if changed {
			delete(ui.results, "model")
		}
		ui.setNotice(ui.accessNotice, "", ui.colors.muted)
		ui.renderChecks()
		ui.setNotice(ui.modelNotice, "已保存 "+model+"。可点击「重新检查接入」测试模型。", ui.colors.success)
	})
}
