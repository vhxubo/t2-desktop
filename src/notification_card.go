package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	lobetheme "github.com/lobehub/lobe-mygo/pkg/theme"
)

// 一条消息在列表里的一行。这一版不再把每条消息包成一张描边卡：左侧分类栏
// 已经说明「在看哪一类」，列表本身只按「谁、做了什么、在什么地方、说了什么」
// 从上往下排，条目之间用一条 1 DIP 的分隔线划开。行从左到右是勾选列、头像、
// 内容列——内容列里依次是元信息头、关联目标、正文与快捷回复。
//
// 未读行的勾选列有一枚复选框、元信息头右端有一枚「标为已读」；已读行两处
// 都留空，行内元素不会左右错位。行尾的「打开原文」是给鼠标的一枚快捷按钮，
// 点行内任何空白处同样会打开这条消息。
//
// 配色取 lobe-mygo 的 token：行底透明，悬停铺 FillTertiary，被勾选时铺主色
// 浅底（PrimaryFill），未读点用 Primary。浅色与暗色主题下是同一套层级。

const (
	// notifAvatarSize 是行首头像的边长。图标与两行文字并排，32 与正文 13 号
	// 字的高度正好齐平。
	notifAvatarSize float32 = 32
	// notifCheckCol 是勾选列的宽度：复选框 16 加一点内缩，已读行留同宽占位。
	notifCheckCol float32 = 22
)

// notificationRow 是列表行入口（feed_rows.go 也按这个名字调用一条消息）。
func (a *app) notificationRow(c *ui.Context, it Item) {
	a.notificationCard(c, it)
}

// notificationGroupHeader 是日期分组标题（今天 / 昨天 / 更早）：小字号、
// 灰字，上方留白比下方多，读起来是「一段新的从这里开始」，而不是又一条消息。
func (a *app) notificationGroupHeader(c *ui.Context, label string) {
	display.Text(c, label, display.TextProps{
		Type: display.TextSecondary, FontSize: 11, Rows: 1,
	}).FillWidth().Padding(10, 14, 4, 14).Shrink(0)
}

// notificationCard 画一条通知：勾选列 + 头像 + 内容列，行尾两枚图标动作。
func (a *app) notificationCard(c *ui.Context, it Item) {
	n := it.Notif
	if n == nil {
		return
	}
	tk := lobetheme.TokensOf(c)
	v := notificationViewOf(n)
	unread := !n.IsRead
	st := a.tabs[notificationTabIndex()]
	reading := st != nil && st.notificationReading(n.ID)
	replying := st != nil && st.quickReplyOpen == n.ID
	selected := st != nil && st.notificationChecked(n.ID)

	row := feedRowSurface(c)
	row.FillWidth().Padding(11, 14).Gap(10).AlignItems(ui.Start)
	if selected {
		// 被勾选的行铺一层主色浅底：勾选状态在行首那个 16 DIP 的小方框里不够
		// 显眼，整行着色才能在长列表里一眼看出「这几条要一起处理」。
		row.Background(tk.PrimaryFillQuaternary)
	}
	row.Children(func() {
		a.notificationCheckCell(c, st, n, unread)
		a.notificationAvatar(c, v)
		ui.Column(c).Grow(1).MinWidth(0).Gap(5).Children(func() {
			a.notificationCardHeader(c, st, n, v, unread, reading, replying)
			a.notificationTargetLine(c, v)
			if v.Body != "" {
				// 正文是这一行的主体：和详情页评论走同一个渲染入口，配图、
				// @提及与 Markdown 链接各走自己的点击，行数不限。
				a.commentBodyView(c, markdownImageSource(v.Body), a.emojis, true)
			}
			if replying {
				a.notificationQuickReplyEditor(c, st, n, v)
			}
			// 已经回过 / 表过态 / 打赏过的，在正文下面补一块本地记账：
			// 只列接口确认成功的动作，失败不在这里留痕。
			a.notificationMyActionsView(c, n, v)
		})
	})
	row.Label("打开消息：" + v.Action)
	row.OnClick(func() {
		// 未读消息把 id 带过去，落地到目标评论后再标为已读。
		id := ""
		if unread {
			id = n.ID
		}
		a.openNotificationTarget(v.TargetURL, id)
	})
}

// notificationCheckCell 是行首的勾选列：未读行给一枚 Lobe 复选框，已读行留
// 同宽的空占位。复选框与行的点击互不影响——点它只改勾选，不会打开消息。
func (a *app) notificationCheckCell(c *ui.Context, st *tabState, n *notification, unread bool) {
	if !unread || st == nil {
		ui.Box(c).Width(notifCheckCol).Shrink(0)
		return
	}
	ui.Box(c).Width(notifCheckCol).Shrink(0).Padding(2, 0, 0, 0).Children(func() {
		was := st.notificationChecked(n.ID)
		checked := was
		choice.Checkbox(c, &checked, "", choice.CheckboxProps{Size: 16}).
			Shrink(0).Label("勾选这条消息").Tooltip("勾选后可批量标记已读")
		if checked != was {
			setNotificationSelected(st, n.ID, checked)
		}
	})
}

// notificationAvatar 是行首头像：有操作者用统一的头像组件（Pro 会员连图标
// 一起画），系统类消息没有操作者，换成一枚主色浅底的表情方块——它在视觉上
// 仍占同样的 32 DIP，正文的起始位置不会跳。表态是聚合事件，取点名里的第一位
// 表态人作头像，和别人的消息一样显示用户；名单里仍只写昵称，不重复画头像。
func (a *app) notificationAvatar(c *ui.Context, v notificationView) ui.Element {
	name, avatar, pro := v.ActorName, v.ActorAvatar, v.ActorIsPro
	if name == "" && len(v.Reaction.People) > 0 {
		first := v.Reaction.People[0]
		name, avatar, pro = first.Name, first.Avatar, first.IsPro
	}
	if name != "" {
		return a.avatarWithPro(c, name, a.avatarBitmap(avatar), notifAvatarSize, pro)
	}
	tk := lobetheme.TokensOf(c)
	return ui.Box(c).Size(notifAvatarSize, notifAvatarSize).Radius(tk.BorderRadiusSM).
		Background(tk.FillTertiary).Center().Shrink(0).Children(func() {
		ui.Text(c, notificationAvatarGlyph(v)).FontSize(16)
	})
}

// notificationAvatarGlyph 给没有操作者的消息配一枚表情：它替代头像，所以按
// 消息类型画，不按文案猜。
func notificationAvatarGlyph(v notificationView) string {
	if len(v.Reaction.Groups) > 0 {
		return v.Reaction.Groups[0].Emoji
	}
	switch v.Kind {
	case "pandora":
		return "🎁"
	case "level_up":
		return "⬆️"
	case "attribute_up":
		return "📈"
	case "badge_unlocked":
		return "🏅"
	case "content_check":
		return "📋"
	case "get_reward":
		return "🪙"
	case "favorite":
		return "⭐"
	case "comment_pin":
		return "📌"
	case "follow":
		return "👤"
	}
	return "🔔"
}

// notificationCardHeader 是元信息头：左边是「谁 做了什么」，右边是未读点、
// 相对时间与两枚图标动作。人名的点击区仍只包住头像与昵称（见 userTag），
// 点后面的句子落回整行的点击——打开这条消息的目标。
func (a *app) notificationCardHeader(c *ui.Context, st *tabState, n *notification, v notificationView, unread, reading, replying bool) {
	tk := lobetheme.TokensOf(c)
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).MinWidth(0).Children(func() {
			switch {
			case len(v.Reaction.Groups) > 0:
				// 表态是聚合事件：句首写「几个人」，表情与名单另起一行，
				// 一条消息里既看得清多少人在表态，也读得完这句话。
				ui.Row(c).Wrap().Gap(4).AlignItems(ui.Center).Children(func() {
					display.Text(c, notificationReactionHeadline(v.Reaction), display.TextProps{
						Strong: true, FontSize: 13, Rows: 1,
					})
					display.Text(c, v.Action, display.TextProps{
						Strong: true, FontSize: 13, Rows: 2,
					})
				})
			case v.ActorName != "":
				ui.Row(c).Wrap().Gap(4).AlignItems(ui.Center).Children(func() {
					a.userTag(c, userTagSpec{
						Name:     v.ActorName,
						Avatar:   v.ActorAvatar,
						Label:    "@" + v.ActorName,
						Size:     13,
						Bold:     true,
						MaxLines: 2,
						Badges:   v.ActorBadges,
						NoAvatar: true,
					})
					display.Text(c, v.Action, display.TextProps{
						Strong: true, FontSize: 13, Rows: 2,
					})
				})
			default:
				text := v.Action
				if v.Kind == "reaction" {
					text = "有人" + text
				}
				display.Text(c, text, display.TextProps{Strong: true, FontSize: 13, Rows: 2})
			}
		})
		if unread {
			ui.Box(c).Size(6, 6).Radius(999).Background(tk.Primary).Shrink(0)
		}
		if when := relativeTime(n.CreatedAt); when != "" {
			display.Text(c, when, display.TextProps{
				Type: display.TextSecondary, FontSize: 11, Rows: 1,
			}).Shrink(0)
		}
		// 回复入口与是否已读无关；「标为已读」只对未读消息有意义。
		a.notificationQuickReplyIcon(c, st, n, v, replying)
		if unread {
			a.notificationReadIcon(c, reading, func() {
				a.markNotificationRead(toastNotifications, n.ID)
			})
		}
		// 别人写的帖子 / 评论可以在消息行里直接表态或打赏，不必先跳详情。
		// 点赞、收藏、收到打赏那些指向自己内容的消息不会出现这两个入口。
		if a.canNotifyInteract(n) {
			a.notificationInteractIcon(c, st, n, v, notifInteractReaction)
			a.notificationInteractIcon(c, st, n, v, notifInteractReward)
		}
		a.notificationOpenIcon(c, v.TargetURL)
	})
}

// notificationTargetLine 是「谁表了什么态 / 挂在哪里 / 补充说明」那几行：
// 表态消息先画表情与名单，其余消息只有帖子标题与结果（金币、检定结果），
// 中间一个中点。都没有时不画这一行——回帖的正文本身就能说明一切。
func (a *app) notificationTargetLine(c *ui.Context, v notificationView) {
	tk := lobetheme.TokensOf(c)
	if v.TargetTitle == "" && v.Detail == "" && len(v.Meta) == 0 && len(v.Reaction.Groups) == 0 {
		return
	}
	ui.Column(c).FillWidth().Gap(2).Children(func() {
		if len(v.Reaction.Groups) > 0 {
			a.notificationReactionLine(c, v.Reaction)
		}
		if v.TargetTitle != "" || v.Detail != "" {
			ui.Row(c).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
				if v.TargetTitle != "" {
					display.Text(c, "《"+v.TargetTitle+"》", display.TextProps{
						FontSize: tk.FontSizeSM, Rows: 1,
					}).TextColor(tk.Link)
				}
				if v.TargetTitle != "" && v.Detail != "" {
					display.Text(c, "·", display.TextProps{
						Type: display.TextSecondary, FontSize: 11, Rows: 1,
					})
				}
				if v.Detail != "" {
					display.Text(c, v.Detail, display.TextProps{
						Type: notificationDetailTextType(v.DetailTone), FontSize: tk.FontSizeSM,
					})
				}
			})
		}
		if len(v.Meta) > 0 {
			display.Text(c, strings.Join(v.Meta, " · "), display.TextProps{
				Type: display.TextSecondary, FontSize: tk.FontSizeSM, Rows: 2,
			})
		}
	})
}

// notificationReadIcon 是行尾的「标为已读」：一枚双勾图标，悬停给说明，
// 点它不会连带打开消息。提交中在同一位置换成小转圈，避免连点。
func (a *app) notificationReadIcon(c *ui.Context, reading bool, onClick func()) {
	if reading {
		b := ui.ButtonBase(c).Size(24, 24).Center().Disabled(true).
			Radius(6).Background(ui.Transparent).Border(1, ui.Transparent)
		b.Label("标为已读").Tooltip("正在标记…")
		b.Children(func() { lobeSpin(c, feedback.SpinProps{CustomSize: 13}) })
		return
	}
	b := action.ActionIcon(c, lucide.CheckCheck(), action.ActionIconProps{
		Variant: action.ActionIconOutlined, Size: lobetheme.Small, GlyphSize: 14,
	})
	b.Label("标为已读").Tooltip("只把这一条标为已读")
	if b.Clicked() {
		onClick()
	}
}

// notificationOpenIcon 是行尾的「打开原文」：一行里唯一一枚淡描边按钮，鼠标
// 不必瞄着「行内空白处」也能打开。点的仍是这条消息的目标，与整行同效。
func (a *app) notificationOpenIcon(c *ui.Context, target string) {
	b := action.ActionIcon(c, lucide.ArrowUpRight(), action.ActionIconProps{
		Variant: action.ActionIconOutlined, Size: lobetheme.Small, GlyphSize: 14,
	})
	b.Label("打开原文").Tooltip("打开这条消息对应的内容")
	if b.Clicked() {
		a.openNotificationTarget(target, "")
	}
}

// hasUnreadItem reports whether the loaded page has any unread message. It
// decides whether 「全部已读」 is meaningful before the unread badge catches up.
func hasUnreadItem(items []Item) bool {
	for _, it := range items {
		if it.Notif != nil && !it.Notif.IsRead {
			return true
		}
	}
	return false
}

/* ------------------------------------------------------------------
   快捷回复
---------------------------------------------------------------- */

// notifQuickReplyFieldHeight 是快捷回复输入框本身的可点击高度。field.Input 的
// 外层行虽有 32 DIP，内层输入框默认却只有一行文字的高度（约 19 DIP），旁边紧挨
// 取消 / 发送，目标太矮容易点偏；显式给高度让整块都能聚焦。
const notifQuickReplyFieldHeight float32 = 32

// notificationQuickReplyIcon 是行尾的「快捷回复」：一枚折返箭头图标，与
// 「标为已读」并排。已读消息也留着这个入口——看过原文之后再回头补一句同样
// 常见，不必先把消息改回未读；v.CanReply 由 notificationQuickReplyTarget
// 判定，缺帖子定位、或三级评论缺挂载点的消息不出现入口。
func (a *app) notificationQuickReplyIcon(c *ui.Context, st *tabState, n *notification, v notificationView, replying bool) {
	if st == nil || n == nil || !v.CanReply || v.ReplyShortID == "" || replying {
		return
	}
	b := action.ActionIcon(c, lucide.CornerDownRight(), action.ActionIconProps{
		Variant: action.ActionIconOutlined, Size: lobetheme.Small, GlyphSize: 14,
	})
	b.Label("快捷回复").Tooltip("直接在这里回复这条消息")
	if b.Clicked() {
		if st.quickReplyPosting {
			a.toast(toastNotifications, "上一条回复还在发送，请稍候")
			return
		}
		st.quickReplyOpen = n.ID
		st.quickReplyDraft = ""
		st.quickReplyFocus = true
	}
}

// notificationQuickReplyEditor 是展开后就地出现的回复框：输入框与取消/发送
// 同一行，回车发送。它接在正文下方，收起后这一行回到原来的高度，不需要为它
// 预留一行。
func (a *app) notificationQuickReplyEditor(c *ui.Context, st *tabState, n *notification, v notificationView) {
	if st == nil || n == nil || !v.CanReply || v.ReplyShortID == "" {
		return
	}
	posting := st.quickReplyPosting
	placeholder := "写一条回复…（回车发送）"
	if v.ActorName != "" {
		placeholder = "回复 @" + v.ActorName + "…（回车发送）"
	}
	// 输入框的 key 固定成这条消息：展开后上下方的兄弟节点变化，焦点不会漂到
	// 别的控件上。
	c.Key("notification-quick-reply-" + n.ID)
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Grow(1).MinWidth(0).Children(func() {
			in := composeInput(c, &st.quickReplyDraft, field.InputProps{
				Placeholder: placeholder, Size: lobetheme.Middle,
			})
			in.Label("快捷回复内容").Bind(&st.quickReplyField).
				Height(notifQuickReplyFieldHeight)
			if st.quickReplyFocus {
				st.quickReplyField.Focus(c)
				st.quickReplyFocus = false
			}
			st.quickReplyField.OnShortcut(c, 0, ui.KeyEnter, func() {
				a.submitNotificationQuickReply(st, n, v)
			})
		})
		if action.Button(c, "取消", action.ButtonProps{
			Size: lobetheme.Middle, Variant: action.Text,
		}).Disabled(posting).Clicked() {
			st.quickReplyOpen = ""
			st.quickReplyDraft = ""
			st.quickReplyFocus = false
		}
		if a.auth == nil || !a.auth.loggedIn() {
			if action.Button(c, "登录", action.ButtonProps{
				Size: lobetheme.Middle, Variant: action.Primary,
			}).Tooltip("登录后回复").Disabled(posting).Clicked() {
				a.submitNotificationQuickReply(st, n, v)
			}
			return
		}
		sendLabel := "发送"
		if posting {
			sendLabel = "发送中"
		}
		if action.Button(c, sendLabel, action.ButtonProps{
			Size: lobetheme.Middle, Variant: action.Primary,
		}).Disabled(posting).Clicked() {
			a.submitNotificationQuickReply(st, n, v)
		}
	})
}

// submitNotificationQuickReply 发一次快捷回复。未登录时先走授权弹窗，登录
// 成功后由用户自己再点发送；缺 write:comment 时同样走授权弹窗。
// 网络结果经 publish 回到 UI 线程，失败保留草稿与输入框。
func (a *app) submitNotificationQuickReply(st *tabState, n *notification, v notificationView) {
	if st == nil || n == nil || st.quickReplyPosting {
		return
	}
	content := strings.TrimSpace(st.quickReplyDraft)
	if content == "" {
		a.toast(toastNotifications, "回复内容不能为空")
		return
	}
	if !v.CanReply || v.ReplyShortID == "" {
		a.toast(toastNotifications, "这条消息暂时无法直接回复，请点开帖子回复")
		return
	}
	if a.auth == nil || !a.auth.loggedIn() {
		a.requestLoginFor(toastNotifications, "登录后才能回复消息。")
		return
	}
	if a.client == nil {
		return
	}
	shortID, target, id := v.ReplyShortID, v.ReplyTarget, n.ID
	st.quickReplyPosting = true
	// 与详情页的评论提交同一个超时；App 的 client 走配置的代理，不另建客户端。
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	go func() {
		defer cancel()
		created, err := a.client.createReply(ctx, shortID, content, target)
		a.publish(func() {
			st.quickReplyPosting = false
			if err != nil {
				a.handleAuthErrorFor(toastNotifications, err)
				a.toast(toastNotifications, "回复失败："+friendlyError(err))
				return
			}
			// 201 常只回 id / 楼层，不带挂载点。按提交时的目标补上，让它和
			// 详情缓存里服务端下发的同一条评论身份一致，回到通知页不会被
			// 当成两条（见 sameLocalReply）。
			if created.ParentID == "" {
				created.ParentID = target.postParentID()
			}
			if created.ReplyCommentID == "" {
				created.ReplyCommentID = target.ID
			}
			// 只有接口确认成功才记账并画到消息下面；失败时草稿原样留着。
			// 记账键与表态 / 打赏共用同一套（见 notificationActionTarget），
			// 同一个目标的三件事才能在一条通知下面一起显示。
			actionShortID, actionCommentID := notificationActionTarget(n, v)
			a.recordNotificationReply(actionShortID, actionCommentID, created, content)
			if st.quickReplyOpen == id {
				st.quickReplyOpen = ""
				st.quickReplyDraft = ""
				st.quickReplyFocus = false
			}
			if v.ActorName != "" {
				a.toast(toastNotifications, "已回复 @"+v.ActorName)
			} else {
				a.toast(toastNotifications, "回复已发送")
			}
			// 回复本身就是对这条消息的处理：顺手标为已读，未读点与角标随之
			// 落账（markNotificationRead 自带在途去重）。
			if !n.IsRead {
				a.markNotificationRead(toastNotifications, id)
			}
		})
	}()
}

/* ------------------------------------------------------------------
   表态行与配色映射
---------------------------------------------------------------- */

// notificationReactionHeadline 是表态消息的句首：几个人用了几种表情。计数
// 拿不到时退回「有人」，句子仍然完整。
func notificationReactionHeadline(o notificationReactionOverview) string {
	if o.Total > 0 {
		return fmt.Sprintf("%d 人", o.Total)
	}
	if n := len(o.People); n > 0 {
		return fmt.Sprintf("%d 人", n)
	}
	return "有人"
}

// notificationReactionLine 画表态消息的「用了什么表情、都有谁」：表情合并成
// 一行胶囊，不同表情不再各占一组括号；人名去重后只出现一次——同一个人用了两
// 种表情也只写一个名字——名字之间用顿号相连，超出上限的人用「等 N 人」收尾。
// 句首的「几个人」与动作在上一行（见 notificationReactionHeadline）。
func (a *app) notificationReactionLine(c *ui.Context, o notificationReactionOverview) {
	tk := lobetheme.TokensOf(c)
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
		for _, g := range o.Groups {
			a.notificationReactionChip(c, g)
		}
		names := o.People
		if len(names) > notificationReactionNamesMax {
			names = names[:notificationReactionNamesMax]
		}
		for i, u := range names {
			if i > 0 {
				display.Text(c, "、", display.TextProps{
					Type: display.TextSecondary, FontSize: 11, Rows: 1,
				})
			}
			a.userTag(c, userTagSpec{
				Name:     u.Name,
				Avatar:   u.Avatar,
				Label:    "@" + u.Name,
				Size:     11,
				Color:    tk.TextSecondary,
				Badges:   u.Badges,
				NoAvatar: true,
			})
		}
		if others := notificationReactionOthers(o, len(names)); others > 0 {
			display.Text(c, fmt.Sprintf("等 %d 人", others), display.TextProps{
				Type: display.TextSecondary, FontSize: 11, Rows: 1,
			})
		}
	})
}

// notificationReactionChip 是一枚表情胶囊：与详情页的表态摘要是同一套圆角
// 胶囊。只有一次表态时不写数字，「👍 1」比「👍」更吵。
func (a *app) notificationReactionChip(c *ui.Context, g notificationReactionGroup) {
	label := g.Emoji
	if g.Count > 1 {
		label = fmt.Sprintf("%s %d", g.Emoji, g.Count)
	}
	display.Tag(c, label, display.TagProps{
		Size: lobetheme.Small, Variant: display.TagFilled, Round: true,
	}).Label(fmt.Sprintf("%s，%d 次表态", g.Emoji, g.Count))
}

// notificationDetailTextType 把补充文案的语气映射成 Lobe 文本的类型，
// 颜色由 display.Text 按 token 给出。
func notificationDetailTextType(tone string) display.TextType {
	switch tone {
	case "success":
		return display.TextSuccess
	case "warning":
		return display.TextWarning
	case "danger":
		return display.TextDanger
	case "primary", "info":
		return display.TextInfo
	}
	return display.TextSecondary
}
