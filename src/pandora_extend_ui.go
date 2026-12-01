package main

import (
	"fmt"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	lobetheme "github.com/lobehub/lobe-mygo/pkg/theme"
)

// 延期入口贴在抽卡卡片下面。报价在抽到盒子和重新进入弹窗时预取，点「延期」
// 只进确认；确认面板复用这张卡片，不叠第二层 Modal。费用与截止时间都来自
// 接口，缺省时不猜，也不写「先查询」之类已经过时的说明。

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
				Disabled(st.extend.loading || st.extend.busy || st.extend.confirm ||
					!pandoraExtendQuoteReady(st.extend.quote)).Clicked() {
				a.pandoraExtendStart()
			}
		})
		switch {
		case st.extend.busy:
			ui.Text(c, "正在延期…").FontSize(11).TextColor(tk.TextSecondary)
		case st.extend.confirm:
			a.pandoraExtendConfirm(c, st)
		case st.extend.loading:
			ui.Text(c, "查询中…").FontSize(11).TextColor(tk.TextSecondary)
		case st.extend.err != "":
			ui.Text(c, st.extend.err).FontSize(11).TextColor(tk.TextSecondary).MaxLines(2)
			if ui.Button(c, "重试").FontSize(11).Clicked() {
				a.loadPandoraExtendCost(pandoraExtendInstanceID(st))
			}
		default:
			if hint := pandoraExtendHint(st.extend.quote); hint != "" {
				ui.Text(c, hint).FontSize(11).TextColor(tk.TextSecondary).MaxLines(2)
			}
		}
	})
}

// pandoraExtendStart 只把已经查到的报价变成扣费确认，不再发只读请求。
func (a *app) pandoraExtendStart() {
	st := a.pandora
	if st == nil || st.busy != "" || st.extend.loading || st.extend.busy ||
		!pandoraExtendQuoteReady(st.extend.quote) {
		return
	}
	st.extend.confirm = true
}

func pandoraExtendHint(q pandoraExtendQuote) string {
	if !q.Known {
		return ""
	}
	if !q.CanExtend || !q.CostKnown {
		return pandoraExtendReasonText(q.Reason)
	}
	hint := fmt.Sprintf("消耗 %s 金币延期", pandoraCoinsText(q.Cost))
	if q.NewExpireAt != "" {
		hint += "，有效期至 " + pandoraClock(q.NewExpireAt)
	}
	return hint
}

// pandoraExtendConfirm 只留取消与带价格的确认按钮，价格和有效期已经在卡片
// 上方展示，不再重复一遍「不可撤销」。
func (a *app) pandoraExtendConfirm(c *ui.Context, st *pandoraState) {
	price := pandoraCoinsText(st.extend.quote.Cost)
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		if ui.Button(c, "取消").FontSize(11).Disabled(st.extend.busy).Clicked() {
			a.cancelPandoraExtend()
		}
		ui.Spacer(c).Grow(1)
		b := action.Button(c, fmt.Sprintf("消耗 %s 金币延期", price),
			action.ButtonProps{Variant: action.Primary})
		if b.Clicked() {
			a.submitPandoraExtend()
		}
	})
}
