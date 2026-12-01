package main

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	lobeoverlay "github.com/lobehub/lobe-mygo/pkg/overlay"
	lobetheme "github.com/lobehub/lobe-mygo/pkg/theme"
)

// 通知里的快捷表态与打赏。通知 payload 只带帖子 short_id、评论 id 与标题，
// 表态接口要的节点 uuid、表态摘要中的「我是否选过」只能现读帖子详情；打赏
// 也只需要帖子 / 评论定位。这里沿用 interact.go 的端点、请求体与幂等规则，
// 只是把入口与弹层贴在消息行上，不构造一整个 detailState。
//
// 只对「别人写的帖子 / 评论」开放：自己发的内容不能表态也不能打赏，这与
// 详情页的口径一致（见 interact.go 的 isOwnTarget）。

const (
	notifInteractReaction = "reaction"
	notifInteractReward   = "reward"
	// notifInteractCacheMax 是按需读取的帖子信息上限，超了整组清空：通知里
	// 最可能再操作的是最近几条，没必要为长列表无限留详情。
	notifInteractCacheMax = 40
)

// notificationInteractTarget 是组装表态 / 打赏请求体需要的全部字段。
// CommentID 为空表示目标是帖子本身；Comment 只用于评论表态的通知展示。
type notificationInteractTarget struct {
	ShortID   string
	CommentID string
	AuthorID  string
	NodeID    string
	Title     string
	Path      string
	Comment   string
	ActorName string
	Floor     int
	FlatFloor int
}

// notifInteractCached 是一条帖子按需读取的结果。Replies 只存命中的那条评论
// （通知要表态 / 打赏的评论），不把整页评论都留在内存里。
type notifInteractCached struct {
	Topic   topicDetail
	Replies []replyItem
}

// notificationInteractState 是通知消息行上的一组气泡状态。只记「哪一条、
// 哪种动作、读到哪一步」以及金额 / 幂等键，元素与 Context 都不进状态。
type notificationInteractState struct {
	open bool
	id   string
	kind string

	loading bool
	ready   bool
	err     string
	target  notificationInteractTarget
	stats   []reactionStat
	choices []string
	gen     uint64 // 读详情的代次：换一条消息后，旧回包不再落地

	busy   bool
	subGen uint64
	// amount / rewardKey / rewardSig 与详情页的打赏一致：金额 100～500，
	// 同一笔重试复用幂等键，金额或目标变了才换新键。
	amount     float64
	rewardBusy bool
	rewardErr  string
	rewardGen  uint64
	rewardKey  string
	rewardSig  string
}

/* ------------------------------------------------------------------
    目标判定：哪些通知能行内表态 / 打赏
----------------------------------------------------------------- */

// canNotifyInteract 决定一条消息要不要画出表态与打赏入口。只有回复 / 提及
// 类消息的目标才是别人写的帖子或评论；点赞、收藏、收到打赏这几类指向的是
// 自己的内容，行内不给出会通知对方的入口。
func (a *app) canNotifyInteract(n *notification) bool {
	if n == nil || !notificationInteractKind(n.Type) {
		return false
	}
	target, ok := notificationInteractBase(n)
	if !ok {
		return false
	}
	if a.isOwnAuthor(target.ActorName) {
		return false
	}
	return target.ActorName != "" || target.AuthorID != ""
}

// notificationInteractBase 从通知 payload 里取出能直接拿到的定位字段。节点
// uuid、作者 uuid 与楼层可能缺失，留给下一步读详情补齐。
func notificationInteractBase(n *notification) (notificationInteractTarget, bool) {
	if n == nil {
		return notificationInteractTarget{}, false
	}
	p := n.Payload
	if p == nil {
		return notificationInteractTarget{}, false
	}
	shortID := p.str("postShortId", "post_short_id")
	if shortID == "" {
		if it, ok := parseInAppTopicLink(normalizeSiteHref(p.str("path", "articleLink"))); ok {
			shortID = it.ShortID
		}
	}
	if shortID == "" {
		return notificationInteractTarget{}, false
	}
	slug := p.str("postNodeSlug", "node_slug")
	fallback := "/post/" + shortID
	if slug != "" {
		fallback = "/post/" + url.PathEscape(slug) + "/" + shortID
	}
	if href := normalizeSiteHref(p.str("path", "articleLink")); href != "" {
		if u, err := url.Parse(href); err == nil && strings.HasPrefix(u.Path, "/post/") {
			fallback = u.Path
		}
	}
	return notificationInteractTarget{
		ShortID:   shortID,
		CommentID: p.str("commentId", "comment_id"),
		AuthorID:  firstNonEmpty(n.FromUser.str("id", "uuid"), p.str("authorId", "author_id", "userId", "user_id")),
		NodeID:    p.str("nodeId", "node_id"),
		Title:     firstNonEmpty(p.str("postTitle"), p.str("contentTitle"), p.str("articleTitle")),
		Path:      fallback,
		Comment:   p.str("commentText"),
		ActorName: firstNonEmpty(p.str("alias_name"), authorName(n.FromUser)),
		Floor:     p.num("locatedFloor", "floor"),
		FlatFloor: p.num("flatFloor", "flat_floor"),
	}, true
}

// notificationInteractKind 把消息类型限制在「目标是别人内容」的三类里，
// 与 canNotifyInteract 同一口径。这里再判一次，防止气泡还开着时数据变了。
func notificationInteractKind(typ string) bool {
	switch notificationKind(typ) {
	case "reply", "reply_mention", "mention":
		return true
	}
	return false
}

/* ------------------------------------------------------------------
    按需读取帖子信息
----------------------------------------------------------------- */

// openNotificationInteract 切换当前气泡到这条消息的某种动作。登录检查在打开
// 之前做：未登录走授权弹窗，不打开气泡也不发请求。
func (a *app) openNotificationInteract(st *tabState, n *notification, v notificationView, kind string) {
	if st == nil || n == nil || (kind != notifInteractReaction && kind != notifInteractReward) {
		return
	}
	if !a.auth.loggedIn() {
		st.notifInteract.open = false
		if kind == notifInteractReward {
			a.requestLoginFor(toastNotifications, "登录后才能打赏。")
		} else {
			a.requestLoginFor(toastNotifications, "登录后才能添加表情。")
		}
		return
	}
	if !notificationInteractKind(n.Type) || a.isOwnAuthor(v.ActorName) {
		st.notifInteract.open = false
		return
	}
	target, ok := notificationInteractBase(n)
	if !ok {
		st.notifInteract.open = false
		a.toast(toastNotifications, "这条消息没有可用的帖子，请打开原文后操作")
		return
	}
	s := &st.notifInteract
	s.id = n.ID
	s.kind = kind
	s.err = ""
	s.ready = false
	s.loading = true
	s.busy = false
	s.rewardBusy = false
	s.rewardErr = ""
	s.amount = float64(rewardAmountLo)
	s.target = target
	s.stats = nil
	s.choices = nil
	s.open = true
	s.gen++
	gen := s.gen
	if cached, ok := a.notifInteractCache[target.ShortID]; ok {
		applyNotifInteractCache(s, cached)
		a.mergeLocalNotifReactions(s)
		return
	}
	if a.client == nil {
		s.loading = false
		s.err = "客户端未就绪"
		return
	}
	go a.loadNotificationInteract(st, n, target, gen)
}

// loadNotificationInteract 读帖子详情；评论目标再读第一页扁平评论找到那条
// 评论的作者 uuid、正文与楼层。评论 endpoint 失败不算致命：payload 里可能
// 已经带了作者 uuid，仍能组装请求；否则提交时提示缺少信息。
func (a *app) loadNotificationInteract(st *tabState, n *notification, target notificationInteractTarget, gen uint64) {
	ctx, cancel := context.WithTimeout(context.Background(), interactTimeout)
	defer cancel()
	topic, err := a.client.fetchTopic(ctx, target.ShortID)
	if err != nil {
		a.publish(func() {
			s := &st.notifInteract
			if s.gen != gen || s.id != n.ID {
				return
			}
			s.loading = false
			s.err = friendlyError(err)
		})
		return
	}
	cached := notifInteractCached{Topic: topic}
	if target.CommentID != "" {
		if pg, err := a.client.fetchReplies(ctx, target.ShortID, 1, true); err == nil {
			for _, r := range append(append([]replyItem(nil), pg.Pinned...), pg.Items...) {
				if r.ID == target.CommentID {
					cached.Replies = []replyItem{r}
					break
				}
			}
		}
	}
	a.publish(func() {
		s := &st.notifInteract
		if s.gen != gen || s.id != n.ID {
			return
		}
		s.loading = false
		applyNotifInteractCache(s, cached)
		a.mergeLocalNotifReactions(s)
		if a.notifInteractCache == nil {
			a.notifInteractCache = make(map[string]notifInteractCached)
		}
		if len(a.notifInteractCache) >= notifInteractCacheMax {
			a.notifInteractCache = make(map[string]notifInteractCached)
		}
		a.notifInteractCache[target.ShortID] = cached
	})
}

// applyNotifInteractCache 把读到的详情补进当前目标，并按目标取表态状态与
// 可选表情。节点推荐表情与已有表态合并，已经表过的表情还能再点一次取消。
func applyNotifInteractCache(s *notificationInteractState, cached notifInteractCached) {
	topic := cached.Topic
	if topic.NodeID != "" {
		s.target.NodeID = topic.NodeID
	}
	if title := strings.TrimSpace(topic.Title); title != "" {
		s.target.Title = title
	}
	if path := topicSitePath(&topic); path != "" {
		s.target.Path = path
	}
	if s.target.AuthorID == "" {
		s.target.AuthorID = topic.AuthorID
	}
	var stats []reactionStat
	if s.target.CommentID == "" {
		stats = topic.Reactions
	} else if reply, ok := findReply(cached.Replies, s.target.CommentID); ok {
		if reply.AuthorID != "" {
			s.target.AuthorID = reply.AuthorID
		}
		if reply.Content != "" {
			s.target.Comment = reply.Content
		}
		if reply.Floor > 0 {
			s.target.Floor = reply.Floor
		}
		if reply.FlatFloor > 0 {
			s.target.FlatFloor = reply.FlatFloor
		}
		stats = reply.Reactions
	}
	s.stats = append([]reactionStat(nil), stats...)
	s.choices = reactionChoices(&topic, s.stats)
	s.loading = false
	s.ready = true
}

/* ------------------------------------------------------------------
    提交：表态
----------------------------------------------------------------- */

// submitNotificationReaction 对通知指向的帖子 / 评论表一个表情。接口是
// toggle 语义，本地按当前状态取反；失败回滚，成功提示，幂等由服务端负责
// （表态端点不要 Idempotency-Key）。
func (a *app) submitNotificationReaction(st *tabState, emoji string) {
	if st == nil || emoji == "" {
		return
	}
	s := &st.notifInteract
	if !s.ready || s.busy || !a.auth.loggedIn() || a.client == nil {
		return
	}
	t := s.target
	var topicBody topicReactionBody
	var replyBody replyReactionBody
	if t.CommentID != "" {
		if t.AuthorID == "" || t.NodeID == "" || t.Path == "" {
			a.toast(toastNotifications, "缺少表态所需的信息，请打开原文后重试")
			return
		}
		comment := []rune(t.Comment)
		if len(comment) > 2000 {
			comment = comment[:2000]
		}
		replyBody = replyReactionBody{
			Emoji: emoji, RecUserID: t.AuthorID, Path: t.Path,
			Comment: string(comment), LocatedFloor: t.Floor,
			FlatFloor: t.FlatFloor, NodeID: t.NodeID,
		}
	} else {
		if t.AuthorID == "" || t.NodeID == "" || t.Path == "" || strings.TrimSpace(t.Title) == "" {
			a.toast(toastNotifications, "缺少表态所需的信息，请打开原文后重试")
			return
		}
		topicBody = topicReactionBody{
			Emoji: emoji, RecUserID: t.AuthorID, Path: t.Path,
			PostTitle: t.Title, NodeID: t.NodeID,
		}
	}
	mine := !reactionMine(s.stats, emoji)
	before := append([]reactionStat(nil), s.stats...)
	s.stats = applyReaction(append([]reactionStat(nil), before...), emoji, mine)
	s.busy = true
	s.subGen++
	gen := s.subGen
	id, isReply, shortID, commentID := s.id, t.CommentID != "", t.ShortID, t.CommentID
	actor := a.auth.username()
	ctx, cancel := context.WithTimeout(context.Background(), interactTimeout)
	go func() {
		defer cancel()
		var err error
		if isReply {
			err = a.client.sendReplyReaction(ctx, t.CommentID, replyBody)
		} else {
			err = a.client.sendTopicReaction(ctx, shortID, topicBody)
		}
		a.publish(func() {
			cur := &st.notifInteract
			if cur.id != id || cur.subGen != gen {
				return
			}
			cur.busy = false
			if !a.auth.loggedIn() || a.auth.username() != actor {
				return
			}
			if err != nil {
				cur.stats = before
				if a.handleAuthErrorFor(toastNotifications, err) {
					a.notifyInteractDone(err)
					return
				}
				a.toast(toastNotifications, friendlyError(err))
				a.notifyInteractDone(err)
				return
			}
			// 服务端确认后才落本地账：下次打开这条消息仍能看出我表过态，
			// 取消也记下来，避免气泡里一直高亮一个已经取消的表情。
			a.recordNotificationReaction(shortID, commentID, emoji, mine)
			if mine {
				a.toast(toastNotifications, "已添加表情 "+emoji)
			} else {
				a.toast(toastNotifications, "已取消表情 "+emoji)
			}
			a.notifyInteractDone(nil)
		})
	}()
}

/* ------------------------------------------------------------------
    提交：打赏
----------------------------------------------------------------- */

// submitNotificationReward 提交一笔打赏，幂等键的复用规则与详情页一致：
// 同一目标、同一金额的超时重试用同一个键，中途改金额才换键。
func (a *app) submitNotificationReward(st *tabState) {
	if st == nil {
		return
	}
	s := &st.notifInteract
	if !s.ready || s.rewardBusy || s.busy || !a.auth.loggedIn() || a.client == nil {
		return
	}
	t := s.target
	body := rewardBody{Type: "post", PostID: t.ShortID, Path: t.Path}
	if t.CommentID != "" {
		body = rewardBody{Type: "comment", CommentID: t.CommentID, Path: t.Path}
	}
	amount := rewardAmount(s.amount)
	body.Amount = amount
	sig := fmt.Sprintf("%s|%d|%s|%s", t.ShortID+t.CommentID, amount, body.Type, body.Path)
	if s.rewardKey == "" || s.rewardSig != sig {
		s.rewardKey = randomURLSafe(24)
		s.rewardSig = sig
	}
	key := s.rewardKey
	s.rewardBusy = true
	s.rewardErr = ""
	s.rewardGen++
	gen := s.rewardGen
	id, shortID, commentID := s.id, t.ShortID, t.CommentID
	actor := a.auth.username()
	ctx, cancel := context.WithTimeout(context.Background(), interactTimeout)
	go func() {
		defer cancel()
		err := a.client.sendReward(ctx, key, body)
		a.publish(func() {
			cur := &st.notifInteract
			if cur.id != id || cur.rewardGen != gen {
				return
			}
			cur.rewardBusy = false
			if !a.auth.loggedIn() || a.auth.username() != actor {
				return
			}
			if err != nil {
				if a.handleAuthErrorFor(toastNotifications, err) {
					a.notifyInteractDone(err)
					return
				}
				cur.rewardErr = friendlyError(err)
				a.notifyInteractDone(err)
				return
			}
			cur.rewardKey = ""
			cur.rewardSig = ""
			cur.rewardErr = ""
			cur.open = false
			a.recordNotificationReward(shortID, commentID, amount)
			a.toast(toastNotifications, fmt.Sprintf("已打赏 %d 金币", amount))
			a.notifyInteractDone(nil)
		})
	}()
}

/* ------------------------------------------------------------------
    界面：行尾入口与贴着入口的气泡
----------------------------------------------------------------- */

// notificationInteractIcon 是行尾的表情 / 金币入口。与详情页一样，气泡关着
// 时每个入口都建一个 Popover 接点击；展开时只留当前目标那一个。
func (a *app) notificationInteractIcon(c *ui.Context, st *tabState, n *notification, v notificationView, kind string) {
	if st == nil || n == nil {
		return
	}
	s := &st.notifInteract
	active := s.open && s.id == n.ID && s.kind == kind
	glyph := reactionIcon
	label, tip := "快速表态", "给这条消息的内容加一个表情"
	if kind == notifInteractReward {
		glyph = rewardIcon
		label, tip = "快速打赏", "打赏这条消息的作者"
	}
	b := action.ActionIcon(c, glyph, action.ActionIconProps{
		Variant: action.ActionIconOutlined, Size: lobetheme.Small, GlyphSize: 14, Active: active,
	})
	ink := c.Theme().TextMuted
	if active {
		ink = c.Theme().Accent
		if kind == notifInteractReward {
			ink = c.Theme().Warning
		}
	} else if b.Hovered() {
		ink = c.Theme().Text
	}
	if kind == notifInteractReaction && s.busy || kind == notifInteractReward && s.rewardBusy {
		b.Disabled(true)
	}
	b.TextColor(ink).Label(label).Tooltip(tip)
	if !s.open || (s.id == n.ID && s.kind == kind) {
		lobeoverlay.Popover(c, b, &s.open, lobeoverlay.PopoverProps{
			Placement: lobeoverlay.Bottom,
		}, func() {
			a.notificationInteractPanel(c, st, n, v)
		})
	}
	if b.Clicked() {
		a.openNotificationInteract(st, n, v, kind)
	}
}

// notificationInteractPanel 是气泡内容：先显示读取详情的状态，读好后按动作
// 给表情网格或打赏金额。加载失败时只提示去原文操作，不会发注定失败的请求。
func (a *app) notificationInteractPanel(c *ui.Context, st *tabState, n *notification, v notificationView) {
	if st == nil || n == nil {
		return
	}
	s := &st.notifInteract
	reward := s.kind == notifInteractReward
	ui.Column(c).Width(248).Gap(6).Children(func() {
		title := "快速表态"
		if reward {
			title = "打赏金币"
		}
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			display.Text(c, title, display.TextProps{Strong: true, FontSize: 12, Rows: 1})
			ui.Spacer(c).Grow(1)
			// 气泡里点外面不一定能收起来，给一枚常驻的关闭按钮，加载中与
			// 失败态也能退出。这里用可访问名标出用途，不额外加 Tooltip。
			close := action.ActionIcon(c, lucide.X(), action.ActionIconProps{
				Variant: action.ActionIconBorderless, Size: lobetheme.Small, GlyphSize: 12,
			})
			close.Label("关闭气泡")
			if close.Clicked() {
				s.open = false
			}
		})
		if s.loading {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				lobeSpin(c, feedback.SpinProps{CustomSize: 13})
				display.Text(c, "正在读取帖子信息…", display.TextProps{
					Type: display.TextSecondary, FontSize: 11, Rows: 1,
				})
			})
			return
		}
		if s.err != "" {
			display.Text(c, s.err, display.TextProps{Type: display.TextDanger, FontSize: 11, Rows: 2})
			a.notificationInteractOpenLink(c, v)
			return
		}
		if !a.auth.loggedIn() {
			a.loginHint(c, "登录后才能继续。")
			return
		}
		if !s.ready {
			display.Text(c, "这条消息暂时不能在这里操作，请打开原文。", display.TextProps{
				Type: display.TextSecondary, FontSize: 11, Rows: 2,
			})
			return
		}
		if reward {
			a.notificationRewardPanel(c, st)
		} else {
			a.notificationReactionPanel(c, st)
		}
	})
}

// notificationReactionPanel 复用详情页的表情网格：已有表态高亮，点一下提交
// （再点一次取消），提交期间禁用。
func (a *app) notificationReactionPanel(c *ui.Context, st *tabState) {
	tk := lobetheme.TokensOf(c)
	s := &st.notifInteract
	if len(s.choices) == 0 {
		display.Text(c, "这个节点没有推荐表情，请到帖子详情表态。", display.TextProps{
			Type: display.TextSecondary, FontSize: 11, Rows: 2,
		})
		return
	}
	ui.Row(c).Gap(reactionCellGap).Wrap().Children(func() {
		for _, emoji := range s.choices {
			chosen := emoji
			variant := action.Default
			mine := reactionMine(s.stats, chosen)
			if mine {
				variant = action.Filled
			}
			b := action.StyleButton(c, ui.ButtonBase(c), chosen, action.ButtonProps{
				Size: lobetheme.Small, Variant: variant,
			})
			b.Width(reactionCellWidth).FontSize(17).Label("选择表情 " + chosen).Tooltip("添加 " + chosen)
			if mine {
				b.TextColor(tk.Primary)
			}
			if s.busy {
				b.Disabled(true)
			}
			if b.Clicked() {
				s.open = false
				a.submitNotificationReaction(st, chosen)
			}
		}
	})
}

// notificationRewardPanel 与详情页的打赏气泡同样是一枚金额输入、一排常用
// 金额与一个写明数额的确认按钮，不在这条消息上记本地汇总。
func (a *app) notificationRewardPanel(c *ui.Context, st *tabState) {
	s := &st.notifInteract
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Width(92).AlignItems(ui.Stretch).Children(func() {
			field.InputNumber(c, &s.amount, field.InputNumberProps{
				Min: float64(rewardAmountLo), Max: float64(rewardAmountHi),
				Step: 50, Size: lobetheme.Small,
			}).Label("打赏金额")
		})
		display.Text(c, "金币", display.TextProps{
			Type: display.TextSecondary, FontSize: 11, Rows: 1,
		})
	})
	display.Text(c, "常用金额", display.TextProps{
		Type: display.TextSecondary, FontSize: 11, Rows: 1,
	})
	ui.Row(c).Gap(4).Wrap().Children(func() {
		for _, amount := range rewardPresetAmounts {
			a.notificationRewardAmountChip(c, st, amount)
		}
	})
	display.Text(c, "从余额扣除，确认后不可撤销。", display.TextProps{
		Type: display.TextSecondary, FontSize: 10, Rows: 2,
	})
	if s.rewardErr != "" {
		display.Text(c, s.rewardErr, display.TextProps{
			Type: display.TextDanger, FontSize: 11, Rows: 2,
		})
	}
	ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Spacer(c).Grow(1)
		if s.rewardBusy {
			lobeSpin(c, feedback.SpinProps{CustomSize: 13})
			display.Text(c, "正在打赏…", display.TextProps{
				Type: display.TextSecondary, FontSize: 11, Rows: 1,
			})
			return
		}
		btn := action.Button(c, fmt.Sprintf("打赏 %d 金币", rewardAmount(s.amount)),
			action.ButtonProps{Size: lobetheme.Small, Variant: action.Primary})
		if btn.Clicked() {
			a.submitNotificationReward(st)
		}
	})
}

func (a *app) notificationRewardAmountChip(c *ui.Context, st *tabState, amount int) {
	s := &st.notifInteract
	variant := action.Default
	if rewardAmount(s.amount) == amount {
		variant = action.Primary
	}
	chip := action.StyleButton(c, ui.ButtonBase(c), strconv.Itoa(amount), action.ButtonProps{
		Size: lobetheme.Small, Variant: variant,
	})
	chip.Radius(999).FontSize(11)
	if s.rewardBusy {
		chip.Disabled(true)
	}
	chip.Label(fmt.Sprintf("常用金额 %d 金币", amount)).
		Tooltip(fmt.Sprintf("点一下把金额填成 %d 金币", amount))
	if chip.Clicked() {
		s.amount = float64(amount)
		s.rewardErr = ""
	}
}

// notificationInteractOpenLink 是读详情失败时的兜底：气泡里直接给一枚打开
// 原文的按钮，不让用户对着错误文案无从下手。
func (a *app) notificationInteractOpenLink(c *ui.Context, v notificationView) {
	if action.Button(c, "打开原文", action.ButtonProps{
		Size: lobetheme.Small, Variant: action.Text,
	}).Clicked() {
		a.openNotificationTarget(v.TargetURL, "")
	}
}
