package main

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/field"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	lobetheme "github.com/lobehub/lobe-mygo/pkg/theme"
)

// 通知窗口：通知不再是主窗口里的页面或弹窗，而是一个独立窗口。标题栏的铃铛
// （带未读数值）是它的入口，任何窗口、任何 goroutine 都可以调用
// showNotifications 把它打开。点开一条消息，帖子与评论回到主窗口里打开。
// 数据、长连接与已读落账在 notify.go，单条消息的排版在 notification_card.go，
// 分类栏在 notification_sidebar.go，按日分组在 notification_days.go。
//
// 界面按「消息中心」排：标题栏（入口 + 搜索 + 连接状态 + 窗口按钮）、左侧
// 分类栏、右侧工具行与消息列表、底部快捷键提示。自上而下每层只放同类的
// 东西：搜索是一次查询，工具行是一次批量动作，列表是消息本身。分类栏与
// 工具行都固定不动，只有消息列表滚动——翻到再深的日期也还看得到自己在
// 哪一类里、还剩几条未读。
//
// 配色全部取 lobe-mygo 的 token：窗口底是 BgLayout、消息区是 BgContainer，
// 分类栏与列表之间只画一条描边，不用底色分层。

// 通知窗口的默认尺寸。用 StateKey 记住用户把它放在哪、拉成多大，所以这里
// 只是首次打开时的默认值：分类栏要占一列，比原来的单列窗口宽一些。
const (
	notifWindowWidth     = 820
	notifWindowHeight    = 720
	notifWindowMinWidth  = 640
	notifWindowMinHeight = 460

	// notifHeaderHeight 是标题栏高度：要放得下 32 DIP 的搜索框与窗口按钮。
	notifHeaderHeight float32 = 46
	// notifSearchWidth 是搜索框在标题栏里的宽度：够放提示文案与几个字的关键词，
	// 但不再 Grow 占满整条标题栏——输入框会吃掉指针事件，占满了窗口就拖不动。
	// 窄窗口下可缩到 notifSearchMinWidth，其余空白留给可拖动的占位块。
	notifSearchWidth    float32 = 220
	notifSearchMinWidth float32 = 120
	// notifIconSize / notifIconGlyph 是标题栏图标按钮（刷新、回顶）的方块与
	// 图标尺寸：两枚同尺寸，32 高和窗口按钮齐平，只比通用小按钮大一点。
	notifIconSize  float32 = 32
	notifIconGlyph float32 = 18
	// notifSidebarWidth 是分类栏宽度：容得下四字分类与右端的计数。
	notifSidebarWidth float32 = 148
	// notifToolbarHeight 是批量操作行高度。
	notifToolbarHeight float32 = 42
	// notifHintHeight 是底部快捷键提示行高度。
	notifHintHeight float32 = 30
)

// unreadCountText 是铃铛与标题栏上的数值：三位数以上收成 99+，0 返回空串
// 表示不画数字（常驻一个「0」只是噪音）。
func unreadCountText(n int) string {
	switch {
	case n <= 0:
		return ""
	case n > 99:
		return "99+"
	}
	return fmt.Sprintf("%d", n)
}

// notificationBell 是主窗口标题栏上的通知入口：Lobe 的 ActionIcon 铃铛 +
// 右下角的红色未读角标。图标、悬停态与打开态的底色都交给 ActionIcon，只有
// 红点角标仍是自绘 Box：它要压在图标右下角且不能越出按钮，像素几何被测试
// 断言，Lobe 的 Badge 固定落在内容右上角，替代不了这一定位。图标本身是装饰，
// 可访问名由 Label 提供（「通知（N 条未读）」），读屏与测试都按这个名字找它。
func (a *app) notificationBell(c *ui.Context) {
	t := c.Theme()
	tk := lobetheme.TokensOf(c)
	icon := lucide.Bell()
	if idx := notificationTabIndex(); idx >= 0 {
		icon = tabIcons[idx]
	}
	open := a.notificationWindowVisible()
	b := action.ActionIcon(c, icon, action.ActionIconProps{
		BlockSize: titleBarHeight, GlyphSize: 16, Active: open,
	})
	if count := unreadCountText(a.unread); count != "" && a.notifPrefs().badgeEnabled() {
		// 角标压在铃铛右下角、且留在按钮范围内：ActionIcon 的方块是
		// titleBarHeight×titleBarHeight，角标内缩 2 DIP 既不越出按钮，又贴着图标。
		// 外圈描边用按钮此刻的底色（静止透明、悬停/打开 FillSecondary），压住
		// 铃铛线条时留一条缝，红点不会和图标糊在一起。
		ring := t.Surface
		if open || b.Hovered() {
			ring = tk.FillSecondary
		}
		b.Children(func() {
			ui.Box(c).Absolute().Right(2).Bottom(2).
				MinWidth(14).Height(14).Padding(0, 3).Radius(999).Center().
				Border(1, ring).Background(t.Danger).Children(func() {
				display.Text(c, count, display.TextProps{Strong: true, FontSize: 9, Rows: 1}).
					TextColor(tk.White)
			})
		})
	}
	label := "通知"
	if n := a.unread; n > 0 {
		label = fmt.Sprintf("通知（%d 条未读）", n)
	}
	hint := "打开通知窗口"
	if a.unread > 0 {
		hint = fmt.Sprintf("%d 条未读，点开查看", a.unread)
	}
	b.Label(label).Tooltip(hint)
	b.OnClick(a.showNotifications)
}

/* ------------------------------------------------------------------
   通知窗口：全局入口、显示与关闭
----------------------------------------------------------------- */

// showNotifications 是通知窗口的全局入口：任何窗口、任何 goroutine 都能
// 调用。它把工作挪到主线程，窗口已经开着就只把它带到前台，不会开出第二个。
func (a *app) showNotifications() {
	a.publish(a.showNotificationWindow)
}

// showNotificationWindow 在主线程上真正打开通知窗口。先刷新未读数与列表，
// 再创建窗口：首帧里看到的就是最新的一页，而不是空列表再闪一下。
func (a *app) showNotificationWindow() {
	idx := notificationTabIndex()
	if idx < 0 {
		return
	}
	if !a.auth.loggedIn() {
		a.requestLogin("登录 2Libra 后才能查看「通知」。")
		return
	}
	a.refreshUnread()
	if a.autoLoad {
		a.loadFor(toastNotifications, idx, 1)
	}
	// headless 测试没有主循环：碰 mygo 的窗口会等待一个不存在的处理者，
	// 所以只把状态准备好，测试直接渲染 notificationsWindowView。
	if a.win == nil {
		return
	}
	if win := a.notifWin; win != nil {
		if win.IsMinimized() {
			win.Restore()
		}
		win.Show()
		win.Focus()
		win.Invalidate()
		a.setNotificationWindowShown(true)
		return
	}
	win := a.newAppWindow(mygo.WindowOptions{
		Title:             a.subWindowTitle("通知"),
		Width:             notifWindowWidth,
		Height:            notifWindowHeight,
		MinWidth:          notifWindowMinWidth,
		MinHeight:         notifWindowMinHeight,
		StateKey:          "notifications",
		BackgroundColor:   lobeWindowBackground,
		TitleBarStyle:     mygo.TitleBarHidden, // 和主窗口一样自绘标题栏
		HideWindowButtons: true,
		Content:           ui.View(a.windowView(a.notificationsWindowView)),
	}, toastNotifications)
	a.notifWin = win
	// 显示状态跟着窗口事件走：用户收起、最小化、关掉窗口时铃铛都要跟着变，
	// 不能只按「窗口对象还在不在」判断。
	win.OnShow(func() { a.setNotificationWindowShown(true) })
	win.OnHide(func() { a.setNotificationWindowShown(false) })
	win.OnClosed(func() {
		a.notifWin = nil
		a.setNotificationWindowShown(false)
		a.authGateWindowClosed(toastNotifications)
		a.accountWindowClosed(win)
	})
	a.setNotificationWindowShown(true)
}

// notificationWindowVisible 报告通知窗口此刻是否在屏幕上。
func (a *app) notificationWindowVisible() bool {
	return a.notifShown
}

// setNotificationWindowShown 记下通知窗口的显示状态，并让主窗口重画一次：
// 铃铛的高亮就跟着这个状态。只在主线程调用。
func (a *app) setNotificationWindowShown(shown bool) {
	if a.notifShown == shown {
		return
	}
	a.notifShown = shown
	if a.win != nil {
		a.win.Invalidate()
	}
}

// hideNotificationWindow 收起通知窗口但不销毁：下次从铃铛打开就是同一个
// 窗口、同一个滚动位置。Esc 用它。点开一条消息时不收起，用户回头还能接着看。
func (a *app) hideNotificationWindow() {
	if win := a.notifWin; win != nil {
		a.setNotificationWindowShown(false)
		win.Hide()
	}
}

// closeNotificationWindow 关掉通知窗口：退出登录或「关闭全部」时调用，
// 别让退出前的消息留在屏幕上。关主窗口不碰它。只在主线程调用。
func (a *app) closeNotificationWindow() {
	win := a.notifWin
	if win == nil {
		return
	}
	a.notifWin = nil
	a.setNotificationWindowShown(false)
	win.Close()
}

// showMainWindow 把主窗口带到前台，并让它按当前状态重建：在通知窗口里点开
// 帖子后，主窗口要重新构建才会显示新的详情页。
func (a *app) showMainWindow() {
	win := a.win
	if win == nil {
		return
	}
	if win.IsMinimized() {
		win.Restore()
	}
	win.Show()
	win.Focus()
	win.Invalidate()
}

/* ------------------------------------------------------------------
   通知窗口的界面
----------------------------------------------------------------- */

// notificationsWindowView 是通知窗口的 view。窗口自己带标题栏与窗口按钮，
// 所以这里不需要遮罩，也不占主窗口的位置。
func (a *app) notificationsWindowView(c *ui.Context) {
	a.applyTheme(c)
	tk := lobetheme.TokensOf(c)
	// 消息行等入口可能把链接交给系统浏览器，服务取本窗口自己的那份。
	a.srv = c.Services()
	c.Root().Background(tk.BgLayout)
	// 标记已读等操作的结果以 toast 显示在这个窗口里。
	defer a.drainToasts(c, a.claimsToasts(toastNotifications))
	// Esc 收起窗口而不是退出：消息中心随时可以再打开。
	c.OnShortcut(0, ui.KeyEscape, a.hideNotificationWindow)
	// Cmd/Ctrl+R 刷新当前列表：和浏览器一致的习惯，不必再去够标题栏的小
	// 刷新按钮。窗口级的快捷键，输入框聚焦时也不耽误。
	c.OnShortcut(ui.Cmd, ui.KeyR, a.reloadNotifications)
	// Cmd/Ctrl+↑ 回到最新的一条：长列表里翻到很后面时，不必再把滚轮拨回去。
	c.OnShortcut(ui.Cmd, ui.KeyUp, a.scrollNotificationsTop)

	idx := notificationTabIndex()
	if idx < 0 {
		return
	}
	st := a.tabs[idx]

	ui.Column(c).Fill().Children(func() {
		a.notificationTitleBar(c, st)
		hairline(c, tk.BorderSecondary)
		ui.Row(c).Grow(1).MinHeight(0).FillWidth().AlignItems(ui.Stretch).Children(func() {
			a.notificationSidebar(c, st)
			ui.Column(c).Grow(1).MinWidth(0).MinHeight(0).Background(tk.BgContainer).Children(func() {
				a.notificationToolbar(c, st)
				hairline(c, tk.BorderSecondary)
				a.notificationsList(c, st)
			})
		})
		a.notificationHintBar(c)
	})
	// 缺权限时就在这个窗口里弹授权：消息列表的请求是从这里发起的。
	a.authDialogFor(c, toastNotifications)
}

// hairline 是一条 1 DIP 的分隔线：横向铺满调用方所在的一列。
func hairline(c *ui.Context, color ui.Color) {
	ui.Box(c).FillWidth().Height(1).Shrink(0).Background(color)
}

// notificationTitleBar 是自绘标题栏：左边是铃铛、标题与未读数，搜索框居中，
// 右边是连接状态、刷新、回顶与窗口按钮。整条可拖动窗口、双击最大化。
//
// 搜索挪进标题栏是这一版的取舍：消息中心里「找一条旧消息」和「看新消息」
// 一样常用，搜索框占一行会把它挤成次要动作；放进标题栏后，工具栏整行都能
// 留给批量动作。搜索框只占固定宽度，两侧各留一块不含输入的空白——输入框
// 会截获指针事件，若让它 Grow 铺满标题栏，mygo 的 DragWindow 就收不到按下，
// 窗口反而拖不动；留白分在两侧，看着也像有意的居中，而不是中间缺了一块。
func (a *app) notificationTitleBar(c *ui.Context, st *tabState) {
	tk := lobetheme.TokensOf(c)
	ui.Row(c).Height(notifHeaderHeight).FillWidth().Shrink(0).AlignItems(ui.Center).
		Background(tk.BgContainer).DragWindow().Padding(0, 8).Gap(8).Children(func() {
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			display.Icon(c, lucide.Bell(), display.IconProps{Size: display.IconSmall}).
				TextColor(tk.Primary)
			display.Text(c, "通知", display.TextProps{Strong: true, FontSize: 13, Rows: 1})
			if count := unreadCountText(a.unread); count != "" {
				display.Tag(c, count, display.TagProps{
					Variant: display.TagSolid, Color: display.TagError,
					Size: lobetheme.Small, Round: true,
				}).Label(fmt.Sprintf("%s 条未读", count))
			}
		})
		// 搜索框两侧的空白专门留给拖动：都不处理输入，落在上面的按下会交给
		// 父行的 DragWindow。父行居中对齐，空 Box 会塌成零高，显式给标题栏
		// 高度保证能点到；两块一起伸缩，搜索框因此停在标题栏中间。
		ui.Box(c).Height(notifHeaderHeight).Grow(1).MinWidth(0)
		ui.Box(c).Width(notifSearchWidth).MinWidth(notifSearchMinWidth).Children(func() {
			a.notificationSearch(c, st)
		})
		ui.Box(c).Height(notifHeaderHeight).Grow(1).MinWidth(0)
		a.notificationStreamStatus(c)
		a.refreshIconButton(c, st.loading, notifIconSize, notifIconGlyph, func() {
			a.reloadNotifications()
		})
		a.notificationTopButton(c, st)
		titleBarButton(c, titleMinimize, "最小化", func() {
			if win := a.notifWin; win != nil {
				win.Minimize()
			}
		})
		titleBarButton(c, titleClose, "关闭", func() {
			if win := a.notifWin; win != nil {
				win.Close()
			}
		})
	})
}

// notificationSearch 是标题栏里的关键词搜索：在自己的通知里按内容过滤
// （接口的 keyword 参数，1–50 字，忽略大小写的包含匹配）。只有回车才发请求
// ——接口按次计配额，用户还在打字时不该把中间状态发出去；清空输入框（右侧
// 的清除按钮）立即退回不带关键词的列表。
func (a *app) notificationSearch(c *ui.Context, st *tabState) {
	var in ui.Element
	cleared := strings.TrimSpace(st.keywordDraft) == "" && st.keyword != ""
	in = field.SearchBar(c, &st.keywordDraft, field.SearchBarProps{
		Placeholder: "搜索通知内容",
		Size:        lobetheme.Middle,
		Variant:     field.InputFilled,
		ShortKey:    "mod+k",
		OnSearch: func(q string) {
			if in.Composing() {
				return // 输入法组合中的回车是确认候选词，不是搜索
			}
			a.applyNotificationKeyword(st, q)
		},
	})
	in.Label("搜索通知内容").MaxLength(notificationKeywordMax)
	if cleared {
		a.applyNotificationKeyword(st, "")
	}
}

// notificationTopButton 是标题栏里的「返回顶部」：列表滚离顶部之后才可用，
// 点一下直接回到最新的一条（Cmd/Ctrl+↑ 同效）。位置恒定，只是随是否可回顶
// 变灰，不会因为出现 / 消失把旁边的刷新按钮挤来挤去。
func (a *app) notificationTopButton(c *ui.Context, st *tabState) {
	b := action.ActionIcon(c, lucide.ArrowUp(), action.ActionIconProps{
		BlockSize: notifIconSize, GlyphSize: notifIconGlyph,
	})
	b.Label("返回顶部").Tooltip("回到最新的一条消息")
	b.Disabled(!listScrolled(st))
	b.OnClick(a.scrollNotificationsTop)
}

// scrollNotificationsTop 把消息列表的偏移写回顶部。走 ScrollTo 与窗口里
// 其它「回到第一页」的入口同一套行为，滚动位置由列表自己收敛。
func (a *app) scrollNotificationsTop() {
	idx := notificationTabIndex()
	if idx < 0 {
		return
	}
	a.tabs[idx].list.ScrollTo(0, ui.Start)
}

// notificationStreamStatus 是实时长连接的状态灯：一个 6 DIP 的圆点加一句
// 短说明。关掉长连接是用户的选择，所以写「轮询中」而不是「未连接」。
func (a *app) notificationStreamStatus(c *ui.Context) {
	tk := lobetheme.TokensOf(c)
	text, dot := "未连接", tk.TextSecondary
	switch {
	case !a.notifPrefs().streamEnabled():
		text = "轮询中"
	case a.streamLive:
		text, dot = "已连接", tk.Success
	}
	ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Box(c).Size(6, 6).Radius(999).Background(dot).Shrink(0)
		display.Text(c, text, display.TextProps{
			Type: display.TextSecondary, FontSize: 11, Rows: 1,
		})
	})
}

// smallAction 是各窗口复用的一枚轻量文字按钮：直接用 Lobe 的 Button（文字
// 变体自带透明底与悬停底色），不再给通用 ui.Button 手涂背景、描边与字号。
// 操作结果仍由 toast 报告，所以这里不留内联反馈。
func (a *app) smallAction(c *ui.Context, label string, disabled bool, onClick func()) {
	b := action.Button(c, label, action.ButtonProps{Size: lobetheme.Small, Variant: action.Text})
	b.Disabled(disabled).Shrink(0)
	if b.Clicked() {
		onClick()
	}
}

// refreshIconButton 是各窗口标题行共用的图标式「刷新」：平时只画一枚
// lucide.RefreshCw，鼠标扫过时给 Lobe ActionIcon 的浅底与说明；请求在途时
// 退成同尺寸的禁用转圈，避免连点。box/glyph 决定按钮与图标大小，通知窗口的
// 标题栏用大一号的版本。label 仍是「刷新」，读屏与点击测试都按这个名字找它。
func (a *app) refreshIconButton(c *ui.Context, busy bool, box, glyph float32, onClick func()) {
	const label, tip = "刷新", "重新加载"
	if busy {
		b := ui.ButtonBase(c).Size(box, box).Center().Disabled(true).
			Radius(6).Background(ui.Transparent).Border(1, ui.Transparent)
		b.Label(label).Tooltip(tip)
		b.Children(func() { lobeSpin(c, feedback.SpinProps{CustomSize: glyph}) })
		return
	}
	b := action.ActionIcon(c, lucide.RefreshCw(), action.ActionIconProps{
		BlockSize: box, GlyphSize: glyph,
	})
	b.Label(label).Tooltip(tip)
	b.OnClick(onClick)
}

// smallRefreshButton 是多数标题行用的 24 DIP 版本；通知窗口标题栏更高，
// 直接调 refreshIconButton 用大一号尺寸。
func (a *app) smallRefreshButton(c *ui.Context, busy bool, onClick func()) {
	a.refreshIconButton(c, busy, 24, 14, onClick)
}

// notificationToolbar 是消息区顶部的一次批量动作：左边是「全选本页」与已选
// 条数，右边是「已读选中 / 已读本页 N / 全部已读」。只放动作，不放状态——
// 未读数、连接状态与分类都在标题栏和分类栏上。
func (a *app) notificationToolbar(c *ui.Context, st *tabState) {
	tk := lobetheme.TokensOf(c)
	unread := unreadNotificationIDs(st.items)
	selected := notificationSelectionCount(st)
	all := len(unread) > 0 && selected >= len(unread)
	ui.Row(c).FillWidth().Shrink(0).Height(notifToolbarHeight).Padding(0, 14).
		Gap(10).AlignItems(ui.Center).Children(func() {
		checked := all
		box := choice.Checkbox(c, &checked, "全选本页", choice.CheckboxProps{
			Size: 16, Indeterminate: selected > 0 && !all,
		})
		box.Label("全选本页").Tooltip("勾选本页所有未读消息").Disabled(len(unread) == 0)
		if checked != all {
			a.selectLoadedNotifications(st, checked)
		}
		display.Text(c, fmt.Sprintf("已选 %d 条", selected), display.TextProps{
			Type: display.TextSecondary, FontSize: tk.FontSizeSM, Rows: 1,
		})
		ui.Spacer(c).Grow(1)
		if selected > 0 {
			if action.Button(c, "已读选中", action.ButtonProps{
				Size: lobetheme.Small,
			}).Tooltip("把勾选的未读消息标为已读").Clicked() {
				a.markSelectedNotificationsRead(toastNotifications)
			}
		}
		// 「已读本页」= 把当前已加载的未读消息一次性标为已读；它与站点 Web 的
		// 同名操作一致，底层就是一次带 id 列表的 POST。
		label := "已读本页"
		if n := len(unread); n > 0 {
			label = fmt.Sprintf("已读本页 %d", n)
		}
		b := action.Button(c, label, action.ButtonProps{Size: lobetheme.Small})
		b.Disabled(st.loading || len(unread) == 0)
		if b.Clicked() {
			a.markLoadedNotificationsRead(toastNotifications)
		}
		if action.Button(c, "全部已读", action.ButtonProps{
			Size: lobetheme.Small, Variant: action.Primary,
		}).Disabled(st.markingAll || (a.unread == 0 && !hasUnreadItem(st.items))).Clicked() {
			a.markAllNotificationsRead(toastNotifications)
		}
	})
}

// selectLoadedNotifications 勾选 / 取消勾选本页所有未读消息。已读消息不进勾选
// 表——它们没有可提交的已读动作，混进来只会让「已选 N 条」与实际请求不一致。
func (a *app) selectLoadedNotifications(st *tabState, on bool) {
	if st == nil {
		return
	}
	if !on {
		st.clearNotificationSelected()
		return
	}
	for _, id := range unreadNotificationIDs(st.items) {
		setNotificationSelected(st, id, true)
	}
}

// notificationHintBar 是底部一行快捷键提示：键帽用 Lobe 的 Hotkey，说明用小
// 字号。只列真的按得出来的键——多余的一行「快捷键」比没有更吵。
func (a *app) notificationHintBar(c *ui.Context) {
	tk := lobetheme.TokensOf(c)
	hints := []struct{ keys, label string }{
		{"mod+k", "搜索"},
		{"mod+r", "刷新"},
		{"mod+up", "回顶"},
		{"space", "勾选"},
		{"enter", "回复"},
		{"esc", "收起"},
	}
	ui.Row(c).FillWidth().Shrink(0).Height(notifHintHeight).Padding(0, 14).
		Background(tk.BgContainer).BorderWidth(1, 0, 0, 0).BorderColor(tk.BorderSecondary).
		Gap(14).AlignItems(ui.Center).Children(func() {
		for _, h := range hints {
			ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
				display.Hotkey(c, h.keys, display.HotkeyProps{
					Variant: display.HotkeyOutlined, Compact: true, Size: lobetheme.Small,
				})
				display.Text(c, h.label, display.TextProps{
					Type: display.TextSecondary, FontSize: 11, Rows: 1,
				})
			})
		}
	})
}

// notificationPinnedNote 说明「刚标为已读的消息还留在原位」：未读筛选里
// 已读的条目不会立刻消失，避免正在读的那一条突然被抽走；刷新或切换分类后
// 才真正从「未读」里移除。
func (a *app) notificationPinnedNote(c *ui.Context, st *tabState) {
	if st.filter != notificationFilterUnread {
		return
	}
	read := 0
	for _, it := range st.items {
		if it.Notif != nil && it.Notif.IsRead {
			read++
		}
	}
	if read == 0 {
		return
	}
	display.Text(c, fmt.Sprintf("本页 %d 条已标为已读，仍留在原位；刷新后从「未读」中移除。", read),
		display.TextProps{Type: display.TextSecondary, FontSize: 11, Rows: 2}).
		FillWidth().Shrink(0).Padding(8, 14, 6, 14)
}

// notificationsList 画窗口里的消息区：加载中、错误、空状态与列表。
func (a *app) notificationsList(c *ui.Context, st *tabState) {
	switch {
	case st.loading && len(st.items) == 0:
		ui.Column(c).Grow(1).MinHeight(0).Center().Gap(10).Children(func() {
			lobeSpin(c, feedback.SpinProps{CustomSize: 28})
			display.Text(c, "正在加载通知…", display.TextProps{
				Type: display.TextSecondary, Rows: 1,
			})
		})
	case st.err != "":
		ui.Column(c).Grow(1).MinHeight(0).Center().Gap(12).Padding(24).Children(func() {
			feedback.Alert(c, "加载失败", feedback.AlertProps{
				Type: feedback.Error, Variant: feedback.Soft,
				Description: st.err, Selectable: true,
			})
			ui.Row(c).Gap(8).Children(func() {
				if action.Button(c, "重试", action.ButtonProps{Size: lobetheme.Small}).Clicked() {
					a.reloadNotifications()
				}
				if strings.Contains(st.err, "登录") || strings.Contains(st.err, "授权") {
					if action.Button(c, "去授权", action.ButtonProps{
						Size: lobetheme.Small, Variant: action.Primary,
					}).Clicked() {
						a.requestLoginFor(toastNotifications, "登录并授权后才能继续查看「通知」。")
					}
				}
			})
		})
	case len(st.items) == 0:
		// 关键词筛选没有结果与「本来就没有通知」是两回事：前者要给出关键词
		// 与清除入口，后者才该建议去别的分类看看。
		if st.keyword != "" {
			display.Empty(c, display.EmptyProps{
				Icon:        lucide.Search(),
				Title:       "没有匹配的通知",
				Description: "没有找到包含「" + st.keyword + "」的消息。换个关键词，或者清空搜索框。",
				Action: func() {
					if action.Button(c, "清除搜索", action.ButtonProps{
						Size: lobetheme.Small,
					}).Clicked() {
						a.applyNotificationKeyword(st, "")
					}
				},
			})
			return
		}
		meta := notificationFilterAt(st.filter)
		display.Empty(c, display.EmptyProps{
			Icon: lucide.Inbox(), Title: meta.EmptyTitle, Description: meta.EmptyHint,
			Action: func() {
				if st.filter != notificationFilterAll {
					if action.Button(c, "查看全部", action.ButtonProps{
						Size: lobetheme.Small,
					}).Clicked() {
						a.setNotificationFilter(notificationFilterAll)
					}
				}
			},
		})
	default:
		idx := notificationTabIndex()
		rows := notificationListRows(st.items, time.Now())
		st.list.Key = func(i int) any {
			if i < 0 || i >= len(rows) {
				return i
			}
			if rows[i].head != "" {
				return "head:" + rows[i].head
			}
			return rows[i].item.Key
		}
		a.notificationPinnedNote(c, st)
		tkList := lobetheme.TokensOf(c)
		ui.List(c, &st.list, len(rows), func(i int) {
			if rows[i].head != "" {
				a.notificationGroupHeader(c, rows[i].head)
				return
			}
			// 一条消息一行，行与行之间一条 1 DIP 的分隔线：条目边界靠这条
			// 细线，不靠卡片描边与间距，一屏能多放两条。
			ui.Column(c).FillWidth().Children(func() {
				a.notificationCard(c, rows[i].item)
				hairline(c, tkList.BorderSecondary)
			})
		}).Grow(1).MinHeight(0)
		a.loadMoreFooter(c, st.moreErr, st.loading, func() {
			a.loadFor(toastNotifications, idx, st.page)
		})
		// 无限滚动：滚到底且还有下一页时自动加载。续拉失败后停在提示上，
		// 等用户点「重试」，避免每次重建都重发同一个失败的请求。
		if st.loaded && !st.loading && st.moreErr == "" && !st.noMore &&
			len(st.items) > 0 && st.list.AtEnd() {
			hasMore := st.totalPages == 0 || st.page < st.totalPages
			if hasMore {
				a.loadFor(toastNotifications, idx, st.page+1)
			}
		}
	}
}

// applyNotificationKeyword 应用或清除关键词并从第一页重拉。服务端按关键词
// 重新查询并按时间倒序返回，旧的页码没有意义，所以整份列表清掉重来。
func (a *app) applyNotificationKeyword(st *tabState, keyword string) {
	keyword = strings.TrimSpace(keyword)
	if utf8.RuneCountInString(keyword) > notificationKeywordMax {
		a.toast(toastNotifications,
			fmt.Sprintf("关键词最多 %d 个字", notificationKeywordMax))
		return
	}
	if keyword == st.keyword {
		return
	}
	st.keyword = keyword
	st.keywordDraft = keyword
	resetNotificationQuickReply(st)
	st.items = nil
	st.clearNotificationSelected()
	st.loaded = false
	st.loading = false
	st.noMore = false
	st.err = ""
	st.moreErr = ""
	st.page = 1
	st.list.ScrollTo(0, ui.Start)
	if idx := notificationTabIndex(); idx >= 0 {
		a.loadFor(toastNotifications, idx, 1)
	}
}

// setNotificationFilter 切换分类：清掉旧页的勾选与滚动位置，按新的
// type / unread_only 参数重拉第一页。
func (a *app) setNotificationFilter(filter int) {
	idx := notificationTabIndex()
	if idx < 0 {
		return
	}
	st := a.tabs[idx]
	if st.filter == filter {
		return
	}
	st.filter = filter
	resetNotificationQuickReply(st)
	st.items = nil
	st.clearNotificationSelected()
	st.loaded = false
	st.loading = false
	st.noMore = false
	st.err = ""
	st.moreErr = ""
	st.page = 1
	st.list.ScrollTo(0, ui.Start)
	a.loadFor(toastNotifications, idx, 1)
}

func (a *app) reloadNotifications() {
	idx := notificationTabIndex()
	if idx < 0 {
		return
	}
	st := a.tabs[idx]
	if st.loading {
		return
	}
	resetNotificationQuickReply(st)
	st.loaded = false
	st.items = nil
	st.clearNotificationSelected()
	st.err = ""
	st.moreErr = ""
	st.noMore = false
	st.list.ScrollTo(0, ui.Start)
	a.loadFor(toastNotifications, idx, 1)
}

// resetNotificationQuickReply 收起快捷回复并丢掉草稿：列表要被整份替换时，
// 旧消息上的输入框不该继续挂在新列表里。
func resetNotificationQuickReply(st *tabState) {
	if st == nil {
		return
	}
	st.quickReplyOpen = ""
	st.quickReplyDraft = ""
	st.quickReplyFocus = false
}
