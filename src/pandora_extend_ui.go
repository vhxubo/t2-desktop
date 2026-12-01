package main

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	lobetheme "github.com/lobehub/lobe-mygo/pkg/theme"
)

// 延期入口贴在抽卡卡片下面：先查询只读报价，再让用户看着价格确认扣费。
// 没点「延期」之前不发任何报价请求；确认面板与抽卡共用一张卡片，不叠第二层
// Modal。费用与截止时间都来自接口，缺省时不猜。

func (a *app) pandoraExtendSection(c *ui.Context, st *pandoraState) {
	if pandoraExtendInstanceID(st) == "" || st.busy != "" || st.err != "" || st.wait {
		return
	}
	tk := lobetheme.TokensOf(c)
	ui.Column(c).FillWidth().Gap(6).Padding(10, 12).Radius(10).
		Background(tk.FillTertiary).Border(1, tk.Border).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "事件延期").FontSize(12).Bold().TextColor(tk.Text)
			ui.Spacer(c).Grow(1)
			if ui.Button(c, "延期").FontSize(11).
				Disabled(st.extend.loading || st.extend.busy || st.extend.confirm).Clicked() {
				a.pandoraExtendStart()
			}
		})
		switch {
		case st.extend.busy:
			ui.Text(c, "正在延期…").FontSize(11).TextColor(tk.TextSecondary)
		case st.extend.confirm:
			a.pandoraExtendConfirm(c, st)
		case st.extend.loading:
			ui.Text(c, "正在查询延期费用…").FontSize(11).TextColor(tk.TextSecondary)
		case st.extend.err != "":
			ui.Text(c, st.extend.err).FontSize(11).TextColor(tk.TextSecondary).MaxLines(2)
			if ui.Button(c, "重试").FontSize(11).Clicked() {
				a.loadPandoraExtendCost()
			}
		default:
			ui.Text(c, pandoraExtendHint(st.extend.quote)).FontSize(11).
				TextColor(tk.TextSecondary).MaxLines(2)
		}
	})
}

// pandoraExtendStart 按报价阶段分流：有报价就进确认，没有才发只读查询。
// 查询与扣费都在各自的状态里去掉重复点击，不需要编辑器式的二次确认。
func (a *app) pandoraExtendStart() {
	st := a.pandora
	if st == nil || st.extend.loading || st.extend.busy {
		return
	}
	q := st.extend.quote
	if q.Known && q.CanExtend && q.CostKnown && q.InstanceID != "" {
		st.extend.confirm = true
		return
	}
	a.loadPandoraExtendCost()
}

func pandoraExtendHint(q pandoraExtendQuote) string {
	if !q.Known {
		return "先查询延期费用，查询不扣金币；确认后才扣费。"
	}
	if !q.CanExtend || !q.CostKnown {
		return pandoraExtendReasonText(q.Reason)
	}
	hint := fmt.Sprintf("消耗 %s 金币延期", pandoraCoinsText(q.Cost))
	if q.NewExpireAt != "" {
		hint += "，延期后有效期至 " + pandoraClock(q.NewExpireAt)
	}
	return hint
}

// pandoraExtendConfirm 是扣币前的最后一步：价格、新的到期时间与「确认后
// 不可撤销」同屏，确认按钮再写一次价格。只有这里的按钮会发 POST。
func (a *app) pandoraExtendConfirm(c *ui.Context, st *pandoraState) {
	tk := lobetheme.TokensOf(c)
	q := st.extend.quote
	price := pandoraCoinsText(q.Cost)
	ui.Column(c).FillWidth().Gap(6).Children(func() {
		ui.Text(c, fmt.Sprintf("确认消耗 %s 金币延期？确认后扣费且不可撤销。", price)).
			FontSize(11).TextColor(tk.TextSecondary).MaxLines(2)
		if q.NewExpireAt != "" {
			ui.Text(c, "延期后有效期至 "+pandoraClock(q.NewExpireAt)).
				FontSize(11).TextColor(tk.TextSecondary)
		}
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			if ui.Button(c, "取消").FontSize(11).
				Disabled(st.extend.busy).Clicked() {
				a.cancelPandoraExtend()
			}
			ui.Spacer(c).Grow(1)
			b := action.Button(c, fmt.Sprintf("消耗 %s 金币延期", price),
				action.ButtonProps{Variant: action.Primary})
			if b.Clicked() {
				a.submitPandoraExtend()
			}
		})
	})
}
