package main

import (
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/display"
	lobetheme "github.com/lobehub/lobe-mygo/pkg/theme"
)

// 通知行下面那块「我做过什么」：本地记账里的回复按发出去的时间顺序列出，
// 表态与打赏各占一行摘要。没有记录时整块不画，行高和以前完全一样。
//
// 只显示接口已经确认成功的结果：写入发生在 submitNotificationQuickReply /
// submitNotificationReaction / submitNotificationReward 的成功回调里，失败
// 留下草稿但不在这里留痕。详情评论里写过的、和这条通知能对上的评论也会
// 由 localRepliesForNotification 从缓存或还开着的详情挂进来（见 notification_actions.go）。

func (a *app) notificationMyActionsView(c *ui.Context, n *notification, v notificationView) {
	shortID, commentID := notificationActionTarget(n, v)
	rec := a.notifActionsFor(shortID, commentID)
	replies := a.localRepliesForNotification(n, v)
	if len(replies) == 0 && len(rec.Reactions) == 0 && len(rec.Rewards) == 0 {
		return
	}
	tk := lobetheme.TokensOf(c)
	ui.Column(c).FillWidth().Gap(3).Padding(6, 8).Radius(8).
		Background(tk.FillTertiary).Children(func() {
		// 最后一道去重按回复正文，而不是整行渲染文字：本地乐观副本没有
		// createdAt，服务端副本带时间，整行文字会因为尾巴上的「· 刚刚」
		// 不同而各画一遍。只要正文一样就只画一遍，时间取更全的那份副本。
		shown := make(map[string]bool, len(replies))
		for _, r := range replies {
			key := cleanExcerptText(localReplyText(r))
			line := notificationMyReplyLineText(r)
			if line == "" || key == "" || shown[key] {
				continue
			}
			shown[key] = true
			display.Text(c, line, display.TextProps{
				Type: display.TextSuccess, FontSize: 11, Rows: 2,
			}).Label(line)
		}
		if len(rec.Reactions) > 0 {
			display.Text(c, "我的表态："+strings.Join(rec.Reactions, " "), display.TextProps{
				Type: display.TextSuccess, FontSize: 11, Rows: 2,
			}).Label("我的表态：" + strings.Join(rec.Reactions, " "))
		}
		if len(rec.Rewards) > 0 {
			var total int
			for _, rw := range rec.Rewards {
				total += rw.Amount
			}
			text := fmt.Sprintf("已打赏 %d 金币", total)
			display.Text(c, text, display.TextProps{
				Type: display.TextWarning, FontSize: 11, Rows: 1,
			}).Label(text)
		}
	})
}

// notificationMyReplyLineText 是一行自己的回复的最终文字：正文压成摘要，
// 尾部接一个时间。可访问名就是这段文字，测试和读屏都按「我的回复」找到它。
func notificationMyReplyLineText(r localActionReply) string {
	content := strings.TrimSpace(r.Content)
	if content == "" {
		content = strings.TrimSpace(r.Reply.Content)
	}
	if content == "" {
		return ""
	}
	line := "我的回复：" + cleanExcerptText(content)
	if when := relativeTime(r.Reply.CreatedAt); when != "" {
		line += " · " + when
	}
	return line
}
