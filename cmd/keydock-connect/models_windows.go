//go:build windows

package main

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/tailscale/walk"
	d "github.com/tailscale/walk/declarative"
	"github.com/yungor-ai/yungor-keydock-connect/internal/desktop"
)

func (ui *nativeWindow) renderModelChoices(previous desktop.State) {
	ui.setControlVisible(ui.models, ui.state.Paired)
	selected := ui.state.Model
	sameDevice := previous.Paired && ui.state.Paired && previous.ModelEnrollment == ui.state.ModelEnrollment
	if sameDevice && previous.Model == selected {
		if choice := ui.selectedModel(); choice != "" {
			selected = choice
		}
	}
	if !sameDevice {
		ui.showModelDetails(false)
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
	current := "待核对"
	if ui.state.Configured && ui.state.Model != "" {
		current = ui.state.Model
	}
	ui.currentModel.SetText(current)
	ui.currentModel.SetToolTipText(current)
	var detail []string
	if ui.state.AssignedModel != "" {
		detail = append(detail, "管理员默认 "+ui.state.AssignedModel)
	}
	switch {
	case ui.modelListCancel != nil:
		detail = append(detail, "正在加载网关模型列表…")
	case ui.state.ModelOptionsError != "":
		detail = append(detail, ui.state.ModelOptionsError)
	case len(ui.state.ModelChecks) == 0:
		detail = append(detail, "网关未返回可检测模型")
	}
	ui.setNotice(ui.modelSummary, strings.Join(detail, "　·　"), ui.colors.muted)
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
	ui.openModelCheck.SetEnabled(idle)
	if popup := ui.modelCheckDialog; popup != nil {
		if popup.checking {
			popup.check.SetText("停止检测")
			popup.check.SetEnabled(ui.cancel != nil && !ui.quitting && !popup.stopping)
		} else {
			popup.check.SetText("检测全部")
			popup.check.SetEnabled(idle && ui.modelListCancel == nil && len(popup.rows.rows) > 0)
		}
	}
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

type modelCheckTable struct {
	walk.TableModelBase
	rows []desktop.ModelCheck
}

type modelCheckDialog struct {
	window                *walk.Dialog
	check                 *walk.PushButton
	table                 *walk.TableView
	empty, notice, detail *walk.TextLabel
	rows                  modelCheckTable
	checking, stopping    bool
}

func (table *modelCheckTable) RowCount() int { return len(table.rows) }

func (table *modelCheckTable) Value(row, col int) interface{} {
	if row < 0 || row >= len(table.rows) {
		return ""
	}
	check := table.rows[row]
	switch col {
	case 0:
		return check.Model
	case 1:
		return modelCheckStatus(check.Status)
	case 2:
		if !check.CheckedAt.IsZero() {
			return check.CheckedAt.Local().Format("01-02 15:04:05")
		}
	}
	return "—"
}

func modelCheckStatus(status string) string {
	switch status {
	case "running":
		return "检测中"
	case "ok":
		return "可调用"
	case "limited":
		return "调用受限"
	case "failed":
		return "暂不可用"
	default:
		return "待验证"
	}
}

func (ui *nativeWindow) showModelCheckDialog() {
	if !ui.openModelCheck.Enabled() || ui.quitting || ui.modelCheckDialog != nil || ui.choosingExportPath || ui.confirmingAction {
		return
	}
	popup := &modelCheckDialog{}
	var closeButton *walk.PushButton
	note := func(target **walk.TextLabel) d.TextLabel {
		return d.TextLabel{AssignTo: target, Visible: false, NoPrefix: true, TextColor: ui.colors.muted, MinSize: d.Size{Width: 350}}
	}
	err := (d.Dialog{
		AssignTo: &popup.window, Title: "模型检测", MinSize: d.Size{Width: 520, Height: 340},
		Font: uiFont(10, false), CancelButton: &closeButton,
		Layout: d.VBox{Margins: d.Margins{Left: 16, Top: 14, Right: 16, Bottom: 14}, Spacing: 8},
		Children: []d.Widget{
			d.Label{Text: "文本调用检测", Font: uiFont(13, true), TextColor: ui.colors.ink},
			d.TextLabel{Text: "只检测当前已接入服务器公布的模型。检测会产生少量模型用量。",
				NoPrefix: true, TextColor: ui.colors.muted, MinSize: d.Size{Width: 350}},
			note(&popup.empty),
			d.TableView{AssignTo: &popup.table, Model: &popup.rows,
				Accessibility: d.Accessibility{Name: "模型文本调用检测结果"}, NotSortableByHeaderClick: true,
				MinSize: d.Size{Height: 175}, LastColumnStretched: true,
				Columns: []d.TableViewColumn{
					{Title: "模型", Width: 215}, {Title: "状态", Width: 84}, {Title: "检测时间", Width: 112},
				}},
			note(&popup.detail),
			note(&popup.notice),
			d.Composite{Layout: d.HBox{MarginsZero: true}, Children: []d.Widget{
				d.HSpacer{},
				d.PushButton{AssignTo: &popup.check, Text: "检测全部", UseLayoutFlags: true,
					MinSize: d.Size{Width: 94, Height: 28}, OnClicked: func() { ui.toggleModelChecks(popup) }},
				d.PushButton{AssignTo: &closeButton, Text: "关闭", UseLayoutFlags: true,
					MinSize: d.Size{Width: 82, Height: 28}, OnClicked: func() { popup.window.Cancel() }},
			}},
		},
	}).Create(ui.window)
	if err != nil {
		if popup.window != nil && !popup.window.IsDisposed() {
			popup.window.Dispose()
		}
		ui.setNotice(ui.modelNotice, "无法打开模型检测窗口。", ui.colors.danger)
		return
	}
	ui.modelCheckDialog = popup
	dismiss := func() {
		if ui.modelCheckDialog == popup {
			ui.modelCheckDialog = nil
			if popup.checking && ui.cancel != nil {
				ui.cancel()
			}
		}
	}
	popup.window.Closing().Attach(func(_ *bool, _ walk.CloseReason) { dismiss() })
	popup.table.CurrentIndexChanged().Attach(func() { ui.updateModelCheckDetail(popup) })
	ui.renderModelChecks(popup, ui.state.ModelChecks)
	ui.enableModelControls()
	popup.window.Run()
	dismiss()
}

func (ui *nativeWindow) renderModelChecks(popup *modelCheckDialog, rows []desktop.ModelCheck) {
	table := &popup.rows
	previous := table.rows
	table.rows = rows
	if !slices.EqualFunc(previous, rows, func(a, b desktop.ModelCheck) bool { return a.Model == b.Model }) {
		table.PublishRowsReset()
	} else {
		for i, check := range rows {
			if check != previous[i] {
				table.PublishRowsChanged(i, i)
			}
		}
	}
	catalogNote := ""
	switch {
	case ui.modelListCancel != nil:
		catalogNote = "正在加载网关模型列表…"
	case ui.state.ModelOptionsError != "":
		catalogNote = ui.state.ModelOptionsError
	case len(rows) == 0:
		catalogNote = "网关未返回可检测模型。请返回主窗口刷新列表。"
	}
	ui.setNotice(popup.empty, catalogNote, ui.colors.muted)
	ui.updateModelCheckDetail(popup)
}

func (ui *nativeWindow) updateModelCheckDetail(popup *modelCheckDialog) {
	index := popup.table.CurrentIndex()
	text := ""
	if index >= 0 && index < len(popup.rows.rows) {
		check := popup.rows.rows[index]
		text = check.Model
		if check.Message != "" {
			text += " · " + check.Message
		}
	}
	ui.setNotice(popup.detail, text, ui.colors.muted)
}

func (ui *nativeWindow) toggleModelChecks(popup *modelCheckDialog) {
	if ui.modelCheckDialog != popup || !popup.check.Enabled() || ui.quitting || ui.choosingExportPath || ui.confirmingAction {
		return
	}
	if popup.checking {
		popup.stopping = true
		ui.enableModelControls()
		ui.setNotice(popup.notice, "正在停止检测…", ui.colors.accent)
		ui.cancel()
		return
	}

	popup.checking = true
	ui.setNotice(popup.notice, "正在逐个检测模型的文本调用…", ui.colors.accent)
	ui.runTask(nil, "", func(ctx context.Context) error {
		return ui.controller.CheckModels(ctx, func() {
			ui.app.Synchronize(func() {
				if ctx.Err() == nil && !ui.quitting && ui.modelCheckDialog == popup {
					ui.renderModelChecks(popup, ui.controller.State().ModelChecks)
				}
			})
		})
	}, func(err error) {
		if ui.modelCheckDialog != popup {
			return
		}
		popup.checking = false
		popup.stopping = false
		ui.enableModelControls()
		switch {
		case errors.Is(err, context.Canceled):
			ui.setNotice(popup.notice, "已停止检测。", ui.colors.muted)
		case err != nil:
			ui.setNotice(popup.notice, err.Error(), ui.colors.danger)
		default:
			ui.setNotice(popup.notice, "已完成文本调用检测。", ui.colors.success)
		}
	})
}
