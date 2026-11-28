package main

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	"github.com/lobehub/lobe-mygo/pkg/motion"
	lobetheme "github.com/lobehub/lobe-mygo/pkg/theme"
)

// listRowTransition 让列表行底色的出现与消失走 Lobe 的 150ms 缓动，和
// display.List 的行过渡保持同一节奏；只过渡颜色，不动几何尺寸。
var listRowTransition = ui.ElementTransition{
	Duration: 150 * time.Millisecond, Ease: motion.EaseOut, Colors: true,
}

// feedRowSurface 给主页列表行铺一层统一的 Lobe 表面：静止时透明，悬停时
// 铺 FillTertiary（与 display.List 行悬停同一 token），圆角取主题，颜色带
// 过渡。调用方只管往里填内容、设内边距并挂点击；这样帖子行、评论行与通知
// 行在同一套视觉语言里，不必各写一套 hover 配色。
func feedRowSurface(c *ui.Context) ui.Element {
	tk := lobetheme.TokensOf(c)
	row := ui.ButtonBase(c).FillWidth().Radius(tk.BorderRadius).Transition(listRowTransition)
	row.Background(ui.Transparent)
	if row.Hovered() {
		row.Background(tk.FillTertiary)
	}
	return row
}

// feedInset 是正文栏两侧的留白：内容区宽于偏好里的页宽时把多余空间等分
// 到两边，让文字栏居中；窗口本身更窄时退回 24 DIP 的最小边距。独立详情
// 窗口是双栏布局，不走这里，页宽偏好不会和双栏比例打架。
func (a *app) feedInset(c *ui.Context) float32 {
	width := float32(a.pageWidth())
	inset := float32(24)
	if w, _ := c.Size(); w > 0 {
		if avail := w - navSidebarWidth - 1; avail > width {
			inset = (avail - width) / 2
		}
	}
	return inset
}

// feedHeader 是正文栏顶部的页头：左边是页面名的大标题，右端依次是
// 节点筛选 chip 与条目数。整块靠留白、字号差与字距分层，不画底纹和方框；
// 配色走 Lobe token，让页头与下方列表行的层次一致。
func (a *app) feedHeader(c *ui.Context, spec tabSpec, st *tabState) {
	tk := lobetheme.TokensOf(c)
	ui.Column(c).FillWidth().Shrink(0).
		Padding(24, a.feedInset(c)+16, 14, a.feedInset(c)+16).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(24).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, spec.Label).FontSize(tk.FontSizeHeading4).FontWeight(600).
					LetterSpacing(-0.4).TextColor(tk.TextHeading).SingleLine()
			})
			if spec.FilterByNode {
				a.feedNodeFilter(c, st)
			}
			if count := feedCountLabel(st); count != "" {
				ui.Text(c, count).FontSize(tk.FontSizeSM).Font(sidebarFont).
					TextColor(tk.TextDescription).SingleLine().Shrink(0)
			}
		})
		a.loginBanner(c)
		a.feedCacheNote(c, st)
	})
}

// feedCacheNote 是页头下方的离线说明：列表来自本地缓存时写清缓存时间，
// 不把旧内容当成刚刷新的内容。
func (a *app) feedCacheNote(c *ui.Context, st *tabState) {
	if st == nil || st.cacheNote == "" {
		return
	}
	tk := lobetheme.TokensOf(c)
	display.Text(c, st.cacheNote, display.TextProps{
		Type: display.TextSecondary, FontSize: tk.FontSizeSM, Rows: 2,
	})
}

// loginBanner 在未登录的页头里摆一条登录入口：侧边栏默认折叠成图标轨，
// 底部的「登录 2Libra」只剩一个图标，不点开很难发现。主页面一进来就能看见
// 这里的「立即登录 / 注册」；登录后、等待授权期间整条收起。
func (a *app) loginBanner(c *ui.Context) {
	if a.auth.loggedIn() || a.loginPending {
		return
	}
	tk := lobetheme.TokensOf(c)
	ui.Row(c).FillWidth().Shrink(0).Margin(16, 0, 0, 0).
		Padding(12, 14, 12, 14).Background(tk.FillTertiary).
		AlignItems(ui.Center).Gap(12).Children(func() {
		display.Text(c, "登录后可发帖、评论和收通知", display.TextProps{
			Strong: true, FontSize: 13, Rows: 1,
		})
		ui.Spacer(c).Grow(1)
		if action.Button(c, "立即登录", action.ButtonProps{
			Size: lobetheme.Small, Variant: action.Primary,
		}).Clicked() {
			a.startLogin()
		}
		if action.Button(c, "注册", action.ButtonProps{Size: lobetheme.Small}).Clicked() {
			a.openSignup()
		}
	})
}

// feedCountLabel 是页头右端的小字：有总数时写「共 N 条」，服务端没给
// 总数的页（最新评论）只写已拿到的条数。滚动加载不显示当前页码。
func feedCountLabel(st *tabState) string {
	n := st.total
	if n <= 0 {
		n = len(st.raw)
	}
	if n <= 0 {
		return ""
	}
	return "共 " + strconv.Itoa(n) + " 条"
}

func (a *app) body(c *ui.Context) {
	st := a.tabs[a.tab]
	spec := a.specFor(a.tab)

	if spec.NeedsAuth && !a.auth.loggedIn() {
		ui.Column(c).Grow(1).Center().Padding(24).Children(func() {
			display.Empty(c, display.EmptyProps{
				Icon:        lucide.Lock(),
				Title:       "「" + spec.Label + "」需要登录",
				Description: "该端点要求 read:me / profile 权限，登录后才会发起请求。",
				Action: func() {
					if action.Button(c, "去登录", action.ButtonProps{Variant: action.Primary}).Clicked() {
						a.requestLogin("「" + spec.Label + "」需要登录 2Libra 后才能查看。")
					}
				},
			})
		})
		return
	}
	// 刷新请求还在防抖 / 节流队列里时，列表可能已经被清掉（点主页清筛选）
	// 或还没加载过。这时候不能把「马上就有数据」误画成「暂无内容」。
	if len(st.items) == 0 && (st.loading || a.sidebarRefresh.hasPending()) {
		ui.Column(c).Grow(1).Center().Children(func() {
			lobeSpin(c, feedback.SpinProps{
				Variant: feedback.SpinNetwork,
				Size:    lobetheme.Large,
				Tip:     "正在加载 " + spec.Label + "…",
			})
		})
		return
	}
	if st.err != "" {
		ui.Column(c).Grow(1).Center().Padding(24).Children(func() {
			display.Empty(c, display.EmptyProps{
				Icon:        lucide.TriangleAlert(),
				Title:       "加载失败",
				Description: st.err,
				Action: func() {
					if action.Button(c, "重试", action.ButtonProps{}).Clicked() {
						a.reloadCurrent()
					}
					if strings.Contains(st.err, "登录") || strings.Contains(st.err, "授权") {
						if action.Button(c, "去授权", action.ButtonProps{}).Clicked() {
							a.requestLogin("登录并授权后才能继续查看「" + spec.Label + "」。")
						}
					}
				},
			})
		})
		return
	}
	if len(st.items) == 0 {
		// 整页都被名单剔除时不能说「暂无内容」：那会让人以为站点真的没帖子。
		if spec.FilterBlocked && st.hidden > 0 {
			ui.Column(c).Grow(1).Children(func() {
				a.feedHeader(c, spec, st)
				ui.Column(c).Grow(1).Center().Padding(24).Children(func() {
					display.Empty(c, display.EmptyProps{
						Icon:        lucide.EyeOff(),
						Title:       "内容已按屏蔽规则隐藏",
						Description: "当前列表的条目都在你的屏蔽名单里。",
						Action: func() {
							if action.Button(c, "管理屏蔽名单", action.ButtonProps{}).Clicked() {
								a.showProfileSettings(profileSettingsFilter)
							}
						},
					})
				})
			})
			return
		}
		// 首页即使没有内容也留住页头：页头标题与节点筛选不能随列表空掉消失。
		if spec.FilterByNode {
			ui.Column(c).Grow(1).Children(func() {
				a.feedHeader(c, spec, st)
				ui.Column(c).Grow(1).Center().Children(func() {
					display.Empty(c, display.EmptyProps{Title: "暂无内容"})
				})
			})
			return
		}
		ui.Column(c).Grow(1).Center().Children(func() {
			display.Empty(c, display.EmptyProps{Title: "暂无内容"})
		})
		return
	}
	// 列表画的是「可见行」而不是 items 本身：最新评论开着连续同用户聚合，
	// 折叠的组在这里只出一行首条评论（展开入口挂在它下面，见 foldRows）。
	// Key 按可见行的条目给，展开 / 收起引起行数变化时列表状态按 key 对齐。
	rows := st.foldRows()
	st.list.Key = func(i int) any {
		if i >= 0 && i < len(rows) {
			return rows[i].item.Key
		}
		return i
	}
	// 正文栏居中：内容区再宽也只排 760 DIP，两侧留白等分。窗口本身比这窄时
	// 退回 24 DIP 的最小边距，不横向挤压文字。
	a.feedHeader(c, spec, st)
	ui.List(c, &st.list, len(rows), func(i int) {
		a.foldRowView(c, rows[i])
	}).Grow(1).Padding(0, a.feedInset(c), 10, a.feedInset(c)).Gap(0)
	a.loadMoreFooter(c, st.moreErr, st.loading, func() {
		a.load(a.tab, st.page)
	})
	// 无限滚动：滚动到列表底部且还有下一页时，自动加载更多，不再依赖
	// 页码按钮。「最新评论」服务端忽略 page，因此只对 pagingPages 的 tab 触发。
	// 续拉失败后停在提示上，等用户点「重试」，否则每次重建都会再发一次注定
	// 失败的请求。
	if spec.Paging == pagingPages && st.loaded && !st.loading && st.moreErr == "" &&
		!st.noMore && (len(st.raw) > 0 || len(st.items) > 0) && st.list.AtEnd() {
		hasMore := st.totalPages == 0 || st.page < st.totalPages
		if hasMore {
			a.load(a.tab, st.page+1)
		}
	}
}

// loadMoreFooter 是无限滚动列表底部的续拉状态行：加载中显示进度，失败时
// 给出原因与「重试」。已有内容时，续拉失败只出现在这里，列表本身保持不动。
// 右侧留出发帖 FAB 的位置：按钮浮在右下角，状态行里的「重试」不能压在它
// 下面，否则点下去会变成发帖。
func (a *app) loadMoreFooter(c *ui.Context, errText string, loading bool, retry func()) {
	if errText == "" && !loading {
		return
	}
	tk := lobetheme.TokensOf(c)
	ui.Row(c).FillWidth().Padding(8, composeFabInset, 8, a.feedInset(c)).Gap(8).AlignItems(ui.Center).Children(func() {
		if errText != "" {
			ui.Text(c, "加载更多失败："+errText).FontSize(tk.FontSizeSM).
				TextColor(tk.Error).MaxLines(2).Grow(1)
			if action.Button(c, "重试", action.ButtonProps{Size: lobetheme.Small}).Clicked() {
				retry()
			}
			return
		}
		lobeSpin(c, feedback.SpinProps{Size: lobetheme.Small})
		ui.Text(c, "正在加载更多…").FontSize(tk.FontSizeSM).TextColor(tk.TextDescription)
	})
}

// rowWith 画一行列表项，由调用方决定点开它的动作。它带悬浮的「加入稍后再看」
// 按钮，只给主窗口信息流（首页等各 tab）用；其它窗口走 rowWithNoWatchLater。
func (a *app) rowWith(c *ui.Context, it Item, open func(Item)) {
	a.rowWithOptions(c, it, open, true)
}

// rowWithNoWatchLater 是不带「加入稍后再看」按钮的行，给主窗口以外的所有
// 列表用：我的、搜索、合集浏览、稍后再看与浏览历史等窗口。稍后再看窗口本身
// 就是待读清单与历史，行尾再挂这个按钮没有意义，浏览历史尤其要干净。
func (a *app) rowWithNoWatchLater(c *ui.Context, it Item, open func(Item)) {
	a.rowWithOptions(c, it, open, false)
}

func (a *app) rowWithOptions(c *ui.Context, it Item, open func(Item), watchLater bool) {
	if it.Notif != nil {
		a.notificationRow(c, it)
		return
	}
	if it.Extra != nil {
		a.richRow(c, it, open, watchLater)
		return
	}
	tk := lobetheme.TokensOf(c)
	titleColor := postReadInk(tk, a.isPostRead(it.ShortID))
	// 统一的 Lobe 行表面：静止透明、悬停 FillTertiary、圆角与过渡取主题。
	// 纵向 padding 与行内间距跟列表密度偏好走，横向 12 对齐 token，字号不变。
	row := feedRowSurface(c).PaddingY(a.rowPadY()).PaddingX(12)
	// 稍后再看按钮是悬浮动作：指针停在行上或键盘焦点落进行内时才出现，
	// 平时让行尾只留回复数；浏览历史这类窗口整行不挂该按钮。
	reveal := watchLater && (row.Hovered() || row.FocusWithin())
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(a.rowGap()).Children(func() {
			// 标题是这一行里唯一的重心：字号明显大于副标题和时效信息，
			// 靠字号与颜色分层：未读用正文色，已读退到四级文字色。字号用
			// Lobe 的 LG（16），比原先的 19 收一档，贴近 Lobe 列表的密度。
			ui.Text(c, it.Title).FontSize(tk.FontSizeLG).MaxLines(2).TextColor(titleColor)
			// 副标题里的作者用统一用户标识渲染：头像跟着 11px 的昵称走，
			// 同时保留「节点 · 昵称 · 发帖时间」的原有顺序；节点名或时间太长时
			// 允许折行，不把右侧的元信息挤出去。Author 为空说明接口没给发帖人
			// （「我的」窗口的 /v1/me/topics、/v1/me/bookmarks 就是这样），
			// 这时整段作者不画，也不退回副标题里的空作者段。元信息整行用
			// 等宽字体，和标题的无衬线体形成两层。
			switch {
			case it.Author != "":
				ui.Row(c).MinWidth(0).AlignItems(ui.Center).Wrap().Font(sidebarFont).
					Children(func() {
						if node := strings.TrimSuffix(it.SubtitlePrefix, " · "); node != "" {
							nodeTagAction(c, nodeTagProps{
								Label: node, Ref: it.Node, OnPick: a.showNodeFeed,
							})
						}
						a.userTag(c, userTagSpec{
							Name:   it.Author,
							Avatar: it.AuthorAvatar,
							Size:   tk.FontSizeSM - 1,
							Color:  tk.TextDescription,
							Badges: it.AuthorBadges,
							Pro:    it.AuthorIsPro,
						})
						// 有节点前缀时后缀自带「 · 」；没有前缀时昵称就是这一段的
						// 开头，得自己补上分隔符，别让「·」落在最前面。
						if suffix := strings.TrimPrefix(it.SubtitleSuffix, " · "); suffix != "" {
							ui.Text(c, " · "+suffix).FontSize(tk.FontSizeSM).
								TextColor(tk.TextDescription).SingleLine()
						}
						// 稍后再看紧跟发帖时间，留在元信息这一行里，不单独占
						// 行尾那一列（行尾只放回复数）。
						a.feedWatchLaterButton(c, it, watchLater, reveal)
					})
			case it.Subtitle != "":
				// 没有作者时 Subtitle 是「节点 · 时间」整段：节点仍拆成 Tag，
				// 剩下的时间保留原来的「 · 」前缀。
				if node := strings.TrimSuffix(it.SubtitlePrefix, " · "); node != "" {
					ui.Row(c).MinWidth(0).AlignItems(ui.Center).Wrap().Font(sidebarFont).
						Children(func() {
							nodeTagAction(c, nodeTagProps{
								Label: node, Ref: it.Node, OnPick: a.showNodeFeed,
							})
							if rest := strings.TrimPrefix(it.Subtitle, node); rest != "" {
								ui.Text(c, rest).FontSize(tk.FontSizeSM).
									TextColor(tk.TextDescription).SingleLine()
							}
							a.feedWatchLaterButton(c, it, watchLater, reveal)
						})
				} else {
					ui.Row(c).MinWidth(0).AlignItems(ui.Center).Font(sidebarFont).Children(func() {
						ui.Text(c, it.Subtitle).FontSize(tk.FontSizeSM).
							TextColor(tk.TextDescription).SingleLine()
						a.feedWatchLaterButton(c, it, watchLater, reveal)
					})
				}
			}
			// 帖子行多一行时效信息：最后回复人、更新时间与最高楼层。没人
			// 回复时没有这一行，右侧的回复数仍显示 0。
			if it.Stats != nil && it.Stats.Replier != "" {
				a.latestReplyRow(c, it, open)
			}
		})
		// 行尾只留回复数；稍后再看按钮已经挪到副标题里，紧跟发帖时间。
		if it.Stats != nil {
			a.postStatsBadge(c, it)
		} else if it.Meta != "" {
			ui.Text(c, it.Meta).FontSize(tk.FontSizeSM).Font(sidebarFont).TextColor(tk.TextDescription).
				SingleLine().Width(190).TextAlign(ui.End)
		}
	})
	// 有 short_id 的帖子/评论在应用内看正文和评论；其余条目保持打开原文。
	// Clickable 留给没有这两种标识、但仍由调用方决定去处（合集行）的情况。
	if it.Clickable || it.ShortID != "" || it.URL != "" {
		row.OnClick(func() { open(it) })
	}
}

// latestReplyRow 是帖子行标题下方的时效行：谁最后回复、多久以前、以及
// 最新（也是最高）楼层。没人回复过的帖子没有这一行；评论与合集行也不会走
// 到这里（它们的 Stats 为 nil）。
//
// 接口给了最后一条回复的评论 id 时，「最后回复 谁」这段文案是个链接：点它
// 带着 CommentID 打开正文，直接定位到那层楼（openDetail 的 focusID）。只有
// 这段文字可点、悬停高亮加下划线，后面的时间与最高楼层只是说明文字，不跟着
// 响应点击或悬停。链接是最内层可点元素，点它不会连带触发外层整行的点击。
// id 未知时退回纯文本，不可点。
func (a *app) latestReplyRow(c *ui.Context, it Item, open func(Item)) {
	st := it.Stats
	tk := lobetheme.TokensOf(c)
	row := ui.Row(c).MinWidth(0).Gap(6).AlignItems(ui.Center).Font(sidebarFont)
	row.Children(func() {
		link := ui.Row(c).Gap(6).AlignItems(ui.Center)
		ink := tk.TextDescription
		if st.LastCommentID != "" && link.Hovered() {
			ink = tk.Primary
		}
		link.Children(func() {
			label := ui.Text(c, "最后回复").FontSize(tk.FontSizeSM).TextColor(ink).SingleLine().Shrink(0)
			name := ui.Text(c, st.Replier).FontSize(tk.FontSizeSM).Bold().TextColor(ink).
				SingleLine().Shrink(1).Ellipsis("…")
			if st.LastCommentID != "" && link.Hovered() {
				label.Underline()
				name.Underline()
			}
		})
		if st.LastCommentID != "" {
			jump := it
			jump.CommentID = st.LastCommentID
			link.Cursor(ui.CursorPointer).OnClick(func() { open(jump) })
			link.Tooltip("跳到最后回复")
		}
		if st.Updated != "" {
			ui.Text(c, "·").FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).Shrink(0)
			ui.Text(c, st.Updated).FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).SingleLine().Shrink(0)
		}
		if st.MaxFloor > 0 {
			ui.Text(c, "·").FontSize(tk.FontSizeSM).TextColor(tk.TextDescription).Shrink(0)
			ui.Textf(c, "%d 楼", st.MaxFloor).FontSize(tk.FontSizeSM).
				TextColor(tk.TextDescription).SingleLine().Shrink(0)
		}
	})
}

// postStatsBadge 是帖子行右端的状态块：置顶角标，以及一个等宽数字表示的
// 回复数。数字只写值、不写「N 回复」，悬停提示负责说明它是什么；没有气泡
// 图标，右端只剩一个安静的计数。
func (a *app) postStatsBadge(c *ui.Context, it Item) {
	// 对齐交给 rowWith 里包住本块与稍后再看按钮的那一行，这里不再自己贴顶或
	// 加顶部留白，否则两块会用不同的中线。
	badge := ui.Row(c).Gap(8).Shrink(0).AlignItems(ui.Center)
	badge.Children(func() {
		if it.Pinned {
			// 置顶用 Lobe 的金色 Tag，和列表里其他角标同一套视觉。
			display.Tag(c, "置顶", display.TagProps{
				Color: display.TagGold,
				Size:  lobetheme.Small,
			})
		}
		// 回复数用无边框 Tag：只留一个安静的计数，和品牌视觉一致。
		display.Tag(c, strconv.Itoa(it.Stats.Replies), display.TagProps{
			Variant: display.TagBorderless,
			Size:    lobetheme.Small,
		})
	})
	badge.Tooltip(strconv.Itoa(it.Stats.Replies) + " 条回复")
}

// openItem 是列表行的默认打开方式：站内帖子进正文，其余交给系统浏览器。
func (a *app) openItem(it Item) {
	switch {
	case it.ShortID != "":
		a.openDetail(it)
	case it.URL != "":
		a.srv.OpenURL(it.URL)
	}
}
