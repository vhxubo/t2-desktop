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
	"github.com/lobehub/lobe-mygo/pkg/layout"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	lobetheme "github.com/lobehub/lobe-mygo/pkg/theme"
)

// 通知卡片：一条消息一张圆角描边卡，卡内按「元信息头 → 关联目标 → 完整正文」
// 三段排，未读卡在元信息头右端带两枚图标动作（快捷回复、标为已读）。卡片随
// 正文自然撑高，不做行数截断；卡片不设底部按钮栏——打开原文就是点卡片本身，
// 已读卡也不再重复一排「已读 / 打开原文」，一屏十几条消息时不会铺满同样的
// 按钮。字距、字号与配色全部取 lobe-mygo 的 token，所以浅色与暗色主题下是
// 同一套层级：卡片浮在 BgLayout 上（浅色 #f8f8f8 上压白卡、暗色 #000 上压
// #0d0d0d），未读卡左侧一条主色竖条，已读卡留同宽占位，两种卡的文字起始
// 位置因此完全对齐。

// notificationRow 是列表行入口（feed_rows.go 也按这个名字调用一条消息）。
// 同帖提示只在通知窗口的列表里给，主窗口里的行没有上一条可比。
func (a *app) notificationRow(c *ui.Context, it Item) {
	a.notificationCard(c, it, false)
}

// notificationCard 画一条通知的完整详情卡。sameTarget 表示上一条消息指向同一个
// 帖子，只在当前已加载列表内做一条轻提示，不改分页归属与顺序。
func (a *app) notificationCard(c *ui.Context, it Item, sameTarget bool) {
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

	// 卡面：Lobe 的 Outlined Block —— 容器色底 + 一圈描边，悬停时描边加深。
	// 整张卡仍是可点的一块，点空白/正文落到这条消息的目标。未读卡的描边比
	// 已读卡重一档，配合左侧主色竖条，扫一眼就能分出读没读过。
	edge := tk.BorderSecondary
	if unread {
		edge = tk.Border
	}
	surface := layout.Block(c, layout.BlockProps{
		Variant: layout.BlockOutlined, Clickable: true,
	}).FillWidth().BorderColor(edge)
	surface.Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Stretch).Padding(10, 12).Gap(10).Children(func() {
			// 未读标识：左侧 3 DIP 主色竖条。已读卡画同宽的透明条，两种卡的
			// 内容不会左右错位（几何被测试断言）。
			bar := ui.Box(c).Width(3).Radius(2).Shrink(0)
			if unread {
				bar.Background(tk.Primary)
			} else {
				bar.Background(ui.Transparent)
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(8).Children(func() {
				a.notificationCardHeader(c, st, n, v, unread, reading, replying, sameTarget)
				if notificationHasTargetRef(v) {
					a.notificationTargetRef(c, v)
				}
				a.notificationParentQuote(c, v)
				if v.Body != "" {
					// 正文是这张卡的主体：和详情页评论走同一个渲染入口，配图、
					// @提及与 Markdown 链接各走自己的点击，行数不限。
					a.commentBodyView(c, markdownImageSource(v.Body), a.emojis, true)
				}
				if v.Detail != "" {
					display.Text(c, v.Detail, display.TextProps{
						Type: notificationDetailTextType(v.DetailTone), FontSize: tk.FontSize,
					})
				}
				if len(v.Meta) > 0 {
					display.Text(c, strings.Join(v.Meta, " · "), display.TextProps{
						Type: display.TextSecondary, FontSize: tk.FontSizeSM, Rows: 2,
					})
				}
				if replying {
					a.notificationQuickReplyEditor(c, st, n, v)
				}
			})
		})
	})
	surface.Label("打开消息：" + v.Action)
	surface.OnClick(func() {
		// 未读消息把 id 带过去，落地到目标评论后再标为已读。
		id := ""
		if unread {
			id = n.ID
		}
		a.openNotificationTarget(v.TargetURL, id)
	})
}

// notificationCardHeader 是元信息头：勾选框、类型标签、时间与未读点一行，
// 操作者与动作另起一行放大。两行分开，扫列表时先看「是什么、谁做的」，
// 不必在一行里挤着读。
func (a *app) notificationCardHeader(c *ui.Context, st *tabState, n *notification, v notificationView, unread, reading, replying, sameTarget bool) {
	tk := lobetheme.TokensOf(c)
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		if unread && st != nil {
			was := st.notificationChecked(n.ID)
			checked := was
			choice.Checkbox(c, &checked, "", choice.CheckboxProps{Size: 14}).
				Shrink(0).Label("勾选这条消息").Tooltip("勾选后可批量标记已读")
			if checked != was {
				setNotificationSelected(st, n.ID, checked)
			}
		}
		variant := display.TagOutlined
		if unread {
			variant = display.TagFilled
		}
		display.Tag(c, v.TypeLabel, display.TagProps{
			Size: lobetheme.Small, Color: notificationTagColor(v.Tone),
			Variant: variant, Round: true,
		}).Shrink(0)
		if v.ActorIsAlias {
			display.Text(c, "匿名", display.TextProps{
				Type: display.TextSecondary, FontSize: tk.FontSizeSM, Rows: 1,
			})
		}
		if sameTarget {
			// 同帖提示：只是当前列表内的视觉关联，不改变条目的分页归属。
			display.Text(c, "· 同一帖子", display.TextProps{
				Type: display.TextSecondary, FontSize: tk.FontSizeSM, Rows: 1,
			})
		}
		ui.Spacer(c).Grow(1)
		if unread {
			ui.Box(c).Size(6, 6).Radius(999).Background(tk.Primary).Shrink(0)
		}
		if when := relativeTime(n.CreatedAt); when != "" {
			display.Text(c, when, display.TextProps{
				Type: display.TextSecondary, FontSize: tk.FontSizeSM, Rows: 1,
			})
		}
		if unread {
			// 时间之后是两枚图标动作：快捷回复、标为已读。做成图标而不是整卡
			// 底的文字按钮，一屏十几条消息时不会铺满重复的按钮。
			a.notificationQuickReplyIcon(c, st, n, v, replying)
			a.notificationReadIcon(c, reading, func() {
				a.markNotificationRead(toastNotifications, n.ID)
			})
		}
	})
	// 内容行：表态消息把表情与人名合到一行，其余消息是「@谁 做了什么」。
	switch {
	case len(v.Reaction.Groups) > 0:
		a.notificationReactionLine(c, v.Reaction, v.Action)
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
				Pro:      v.ActorIsPro,
			})
			display.Text(c, v.Action, display.TextProps{
				Strong: true, FontSize: 13, Rows: 2,
			})
		})
	default:
		action := v.Action
		if v.Kind == "reaction" {
			action = "有人" + action
		}
		display.Text(c, action, display.TextProps{Strong: true, FontSize: 13, Rows: 2})
	}
}

// notificationHasTargetRef 判断要不要画关联目标引用区：只有拿到标题才画。
// 标题就是这条消息的语境，链接地址对读通知的人没有用——要看原文点卡底的
// 「打开原文」，所以引用区不铺 URL。
func notificationHasTargetRef(v notificationView) bool {
	return v.TargetTitle != ""
}

// notificationTargetRef 是关联目标引用区：一行「🔗 《帖子标题》」说明这条消息
// 挂在哪个帖子/文章上。它在正文之上，所以「谁、在什么地方、做了什么」读下来
// 是一条线；原文不另设按钮，点卡片本身就打开它。
//
// 这一行不铺底色：同一张卡里只有「原评论」用浅底引用块，两层灰底叠在一起会
// 分不清哪块是帖子、哪块是被回复的评论。
func (a *app) notificationTargetRef(c *ui.Context, v notificationView) {
	tk := lobetheme.TokensOf(c)
	ui.Row(c).FillWidth().AlignItems(ui.Start).Gap(6).Children(func() {
		display.Icon(c, lucide.Link2(), display.IconProps{Size: display.IconSmall}).Shrink(0)
		display.Text(c, "《"+v.TargetTitle+"》", display.TextProps{
			FontSize: tk.FontSize, Rows: 2,
		})
	})
}

// notificationParentQuote 画被回复的那条原评论：回复类消息只带「对方说了
// 什么」，上下文要靠这一块补齐——一眼看到「他回的是你写的哪一句」。
//
// 原文不在通知 payload 里，由 notification_context.go 按帖子补拉：查到就画，
// 没查到（还没回来 / 拉不到）就不画引用块，通知本身照旧完整。拉取失败或命中
// 不了时不会每帧重试，用户点刷新才重新试一次。
func (a *app) notificationParentQuote(c *ui.Context, v notificationView) {
	if !v.HasParentComment {
		return
	}
	comment, known := a.notificationCommentOf(v.ThreadShortID, v.ThreadCommentID)
	if !known {
		a.ensureNotificationComment(v.ThreadShortID, v.ThreadCommentID)
	}
	text := truncate(cleanText(commentExcerpt(comment.Content)), notificationParentMax)
	if text == "" {
		return
	}
	tk := lobetheme.TokensOf(c)
	// 左侧一条细引线 + 浅底，和上方「关联目标」块区分开：那块是帖子标题，
	// 这块是被回复的评论原文。
	ui.Row(c).FillWidth().AlignItems(ui.Stretch).Gap(8).Padding(6, 8).
		Radius(tk.BorderRadiusSM).Background(tk.FillTertiary).Children(func() {
		ui.Box(c).Width(2).Radius(1).Background(tk.Fill).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
				display.Text(c, "原评论", display.TextProps{
					Strong: true, FontSize: 11, Rows: 1,
				})
				if comment.Author != "" {
					display.Text(c, "@"+comment.Author, display.TextProps{
						Type: display.TextSecondary, FontSize: 11, Rows: 1,
					})
				}
			})
			display.Text(c, text, display.TextProps{
				Type: display.TextSecondary, FontSize: tk.FontSizeSM, Rows: 4,
			})
		})
	})
}

// notificationParentMax 是原评论引用块的字数上限：它是上下文，不是正文，
// 太长会把每条消息都撑成一屏。
const notificationParentMax = 240

// notificationReadIcon 是卡头上的「标为已读」：一枚双勾图标，悬停给说明，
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
		Size: lobetheme.Small, GlyphSize: 14,
	})
	b.Label("标为已读").Tooltip("只把这一条标为已读")
	if b.Clicked() {
		onClick()
	}
}

/* ------------------------------------------------------------------
   快捷回复
---------------------------------------------------------------- */

// notificationQuickReplyIcon 是卡头上的「快捷回复」：一枚折返箭头图标，与
// 「标为已读」并排。只对未读消息出现——已读消息已经看过，不再需要从通知里
// 直接回一句；v.CanReply 由 notificationQuickReplyTarget 判定，缺帖子定位、
// 或三级评论缺挂载点的消息不出现入口。
func (a *app) notificationQuickReplyIcon(c *ui.Context, st *tabState, n *notification, v notificationView, replying bool) {
	if st == nil || n == nil || !v.CanReply || v.ReplyShortID == "" || replying {
		return
	}
	b := action.ActionIcon(c, lucide.CornerDownRight(), action.ActionIconProps{
		Size: lobetheme.Small, GlyphSize: 14,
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

// notificationQuickReplyEditor 是展开后就地出现的回复框：一块浅底的内嵌
// 输入区，输入框与取消/发送同一行，回车发送。它接在正文下方，收起后卡片
// 回到原来的高度，不需要为它预留一行。
func (a *app) notificationQuickReplyEditor(c *ui.Context, st *tabState, n *notification, v notificationView) {
	if st == nil || n == nil || !v.CanReply || v.ReplyShortID == "" {
		return
	}
	tk := lobetheme.TokensOf(c)
	posting := st.quickReplyPosting
	placeholder := "写一条回复…（回车发送）"
	if v.ActorName != "" {
		placeholder = "回复 @" + v.ActorName + "…（回车发送）"
	}
	// 输入框的 key 固定成这条消息：展开后上下方的兄弟节点变化，焦点不会漂到
	// 别的控件上。
	c.Key("notification-quick-reply-" + n.ID)
	ui.Column(c).FillWidth().Gap(6).Padding(8).Radius(tk.BorderRadiusSM).
		Background(tk.FillTertiary).Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Children(func() {
				in := composeInput(c, &st.quickReplyDraft, field.InputProps{
					Placeholder: placeholder, Size: lobetheme.Small,
				})
				in.Label("快捷回复内容").Bind(&st.quickReplyField)
				if st.quickReplyFocus {
					st.quickReplyField.Focus(c)
					st.quickReplyFocus = false
				}
				st.quickReplyField.OnShortcut(c, 0, ui.KeyEnter, func() {
					a.submitNotificationQuickReply(st, n, v)
				})
			})
			if action.Button(c, "取消", action.ButtonProps{
				Size: lobetheme.Small, Variant: action.Text,
			}).Disabled(posting).Clicked() {
				st.quickReplyOpen = ""
				st.quickReplyDraft = ""
				st.quickReplyFocus = false
			}
			if a.auth == nil || !a.auth.loggedIn() {
				if action.Button(c, "登录", action.ButtonProps{
					Size: lobetheme.Small, Variant: action.Primary,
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
				Size: lobetheme.Small, Variant: action.Primary,
			}).Disabled(posting).Clicked() {
				a.submitNotificationQuickReply(st, n, v)
			}
		})
		display.Text(c, "回复会发到这条消息所在的评论下，发送后自动标为已读。",
			display.TextProps{Type: display.TextSecondary, FontSize: 11, Rows: 1})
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
		_, err := a.client.createReply(ctx, shortID, content, target)
		a.publish(func() {
			st.quickReplyPosting = false
			if err != nil {
				a.handleAuthErrorFor(toastNotifications, err)
				a.toast(toastNotifications, "回复失败："+friendlyError(err))
				return
			}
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

// notificationReactionLine 画表态消息的「用了什么表情、都有谁」：表情合并成
// 一行胶囊，不同表情不再各占一组括号；人名去重后只出现一次——同一个人用了两
// 种表情也只写一个名字——名字之间用顿号相连，超出上限的人用「等 N 人」收尾。
// 这一行后面接着的就是这条消息要说什么（「表态了你的帖子」）。
func (a *app) notificationReactionLine(c *ui.Context, o notificationReactionOverview, actionText string) {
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
				Name:   u.Name,
				Avatar: u.Avatar,
				Label:  "@" + u.Name,
				Size:   11,
				Color:  tk.TextSecondary,
				Badges: u.Badges,
				Pro:    u.IsPro,
			})
		}
		if others := notificationReactionOthers(o, len(names)); others > 0 {
			display.Text(c, fmt.Sprintf("等 %d 人", others), display.TextProps{
				Type: display.TextSecondary, FontSize: 11, Rows: 1,
			})
		}
		display.Text(c, actionText, display.TextProps{FontSize: 12, Rows: 1})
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
		Size: lobetheme.Small, Variant: display.TagOutlined, Round: true,
	}).Label(fmt.Sprintf("%s，%d 次表态", g.Emoji, g.Count))
}

// notificationTagColor 把消息语气映射成 Lobe Tag 的状态色，类型标签直接用
// 组件自己的配色，不再给通用文本手涂颜色（空值是中性色）。
func notificationTagColor(tone string) display.TagColor {
	switch tone {
	case "success":
		return display.TagSuccess
	case "warning":
		return display.TagWarning
	case "danger":
		return display.TagError
	case "primary", "info":
		return display.TagInfo
	}
	return display.TagColor("")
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
