package main

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo"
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

// 通知窗口：通知不再是主窗口里的页面或弹窗，而是一个独立的小窗口。标题栏
// 的铃铛（带未读数值）是它的入口，任何窗口、任何 goroutine 都可以调用
// showNotifications 把它打开。点开一条消息，帖子与评论回到主窗口里打开。
// 数据、长连接与已读落账在 notify.go，单条卡片的排版在 notification_card.go。
//
// 界面整体走 Lobe UI：卡片、标签、按钮、勾选框、搜索框、开关、转圈与空状态
// 都用 lobe-mygo 的组件，颜色取 TokensOf(c)。窗口自上而下分三层——标题栏、
// 操作区（状态 + 批量动作 / 搜索 / 分类筛选）、消息列表——每层只放同类的
// 东西，主要动作（未读、全部已读、已读本页、刷新）在上，次要开关（原生通知）
// 沉到筛选行右端，视觉权重比主操作低一档。只有铃铛的红点角标仍是自绘 Box：
// 它压在图标右下角且不能越出标题栏，像素几何被测试断言，Lobe 的 Badge
// 固定落在内容右上角，不能替代这一定位。

// 通知窗口的默认尺寸。用 StateKey 记住用户把它放在哪、拉成多大，所以这里
// 只是首次打开时的默认值。
const (
	notifWindowWidth     = 520
	notifWindowHeight    = 660
	notifWindowMinWidth  = 380
	notifWindowMinHeight = 420

	// notifCardGap 是相邻两张消息卡之间的留白。卡片随正文撑高，靠这条缝隙
	// 和卡面描边区分「哪一段属于哪条消息」。
	notifCardGap = 8

	// notifToolbarBreak 是工具区换一种排法的分界宽度：窄于它时，批量动作
	// 换成第二行、原生通知开关落到筛选条下面，按钮不被挤成省略号。
	notifToolbarBreak = 470
)

// unreadCountText 是铃铛上的数值：三位数以上收成 99+，0 返回空串表示不画
// 数字（标题栏里常驻一个「0」只是噪音）。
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
	// 原评论缓存跟着窗口一起丢掉：退出登录、关闭全部窗口后不该把上一条会话
	// 读到的评论原文留在内存里。
	a.notifThread = nil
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
	// Cmd/Ctrl+R 刷新当前列表：和浏览器一致的习惯，不必再去够右上角的小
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
		a.notificationTitleBar(c)
		layout.Divider(c, layout.DividerProps{})
		ui.Column(c).Grow(1).MinHeight(0).FillWidth().Children(func() {
			// 操作区固定不滚动：状态、批量动作、搜索与分类始终在视野里，
			// 列表再长也不用回去找入口。
			ui.Column(c).FillWidth().Shrink(0).Padding(10, 12, 8, 12).Gap(8).Children(func() {
				a.notificationStatusRow(c, st)
				a.notificationSearchRow(c, st)
				a.notificationFilterRow(c, st)
			})
			layout.Divider(c, layout.DividerProps{})
			// 消息列表：卡片之间留缝，靠卡面与间距区分条目。
			ui.Column(c).Grow(1).MinHeight(0).FillWidth().
				Padding(notifCardGap, 10).Children(func() {
				a.notificationPinnedNote(c, st)
				a.notificationsList(c, st)
			})
		})
	})
	// 缺权限时就在这个窗口里弹授权：消息列表的请求是从这里发起的。
	a.authDialogFor(c, toastNotifications)
}

// notificationTitleBar 是自绘标题栏：拖动窗口、双击最大化，右上角是最小化
// 与关闭。只留标题和窗口按钮——未读数、连接状态与批量动作都挪到下面一行，
// 标题栏不再挤着五种信息。
func (a *app) notificationTitleBar(c *ui.Context) {
	tk := lobetheme.TokensOf(c)
	ui.Row(c).Height(titleBarHeight).FillWidth().AlignItems(ui.Stretch).
		Background(tk.BgLayout).DragWindow().Children(func() {
		ui.Row(c).Grow(1).MinWidth(0).Padding(0, 10).Gap(8).
			AlignItems(ui.Center).Children(func() {
			display.Icon(c, lucide.Bell(), display.IconProps{Size: display.IconSmall}).
				TextColor(tk.Primary)
			display.Text(c, "通知", display.TextProps{Strong: true, FontSize: 13, Rows: 1})
			display.Text(c, "消息中心", display.TextProps{
				Type: display.TextSecondary, FontSize: 11, Rows: 1,
			})
		})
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

// notificationStatusRow 是顶部状态与批量操作行：左边是未读计数与连接状态，
// 右边是「全部已读」「已读本页」「已读选中」与刷新。未读数本身就是「只看
// 未读」的快捷入口：点一下切到未读筛选，再点回到全部。
// 窗口窄到放不下一条时拆成两行——状态与刷新在上、批量动作在下——而不是把
// 每个按钮挤成省略号。
func (a *app) notificationStatusRow(c *ui.Context, st *tabState) {
	status := func() {
		if a.unread > 0 {
			b := action.Button(c, fmt.Sprintf("%d 条未读", a.unread), action.ButtonProps{
				Size: lobetheme.Small, Variant: action.Text,
			})
			b.Shrink(0).Tooltip("只看未读消息；再点一次看全部").OnClick(func() {
				if st.filter == notificationFilterUnread {
					a.setNotificationFilter(notificationFilterAll)
				} else {
					a.setNotificationFilter(notificationFilterUnread)
				}
			})
		} else {
			display.Text(c, "无未读", display.TextProps{
				Type: display.TextSecondary, FontSize: 11, Rows: 1,
			}).Shrink(0)
		}
		a.notificationStreamStatus(c)
	}
	bulk := func() {
		a.smallAction(c, "全部已读", st.markingAll || (a.unread == 0 && !hasUnreadItem(st.items)),
			func() { a.markAllNotificationsRead(toastNotifications) })
		// 「已读本页」= 把当前已加载的未读消息一次性标为已读；它与站点 Web 的
		// 同名操作一致，底层就是一次带 id 列表的 POST。
		loadedUnread := len(unreadNotificationIDs(st.items))
		loadedLabel := "已读本页"
		if loadedUnread > 0 {
			loadedLabel = fmt.Sprintf("已读本页 %d", loadedUnread)
		}
		a.smallAction(c, loadedLabel, st.loading || loadedUnread == 0,
			func() { a.markLoadedNotificationsRead(toastNotifications) })
		if n := notificationSelectionCount(st); n > 0 {
			a.smallAction(c, fmt.Sprintf("已读选中 %d", n), false,
				func() { a.markSelectedNotificationsRead(toastNotifications) })
		}
	}
	if w, _ := c.Size(); w > 0 && w < notifToolbarBreak {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				status()
				ui.Spacer(c).Grow(1)
				a.notificationTopButton(c, st)
				a.smallRefreshButton(c, st.loading, func() { a.reloadNotifications() })
			})
			ui.Row(c).FillWidth().Gap(2).AlignItems(ui.Center).Children(bulk)
		})
		return
	}
	ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
		status()
		ui.Spacer(c).Grow(1)
		bulk()
		a.notificationTopButton(c, st)
		a.smallRefreshButton(c, st.loading, func() { a.reloadNotifications() })
	})
}

// notificationTopButton 是状态行里的「返回顶部」：列表滚离顶部之后才可用，
// 点一下直接回到最新的一条（Cmd/Ctrl+↑ 同效）。
//
// 它固定在状态行、而不是浮在列表右下角：消息卡占满列表宽度，卡底就是操作
// 栏，悬浮按钮一定会压住某张卡的「打开原文」。状态行在窗口顶部固定不动，
// 翻到再深的地方也够得到；按钮位置恒定，只是随是否可回顶变灰，不会因为
// 出现/消失把旁边的刷新按钮挤来挤去。
func (a *app) notificationTopButton(c *ui.Context, st *tabState) {
	b := action.ActionIcon(c, lucide.ArrowUp(), action.ActionIconProps{
		Size: lobetheme.Small,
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

// smallRefreshButton 是各窗口标题行共用的图标式「刷新」：平时只画一枚
// lucide.RefreshCw，鼠标扫过时给 Lobe ActionIcon 的浅底与说明；请求在途时
// 退成同尺寸的禁用转圈，避免连点。label 仍是「刷新」，读屏和点击测试照此命中。
func (a *app) smallRefreshButton(c *ui.Context, busy bool, onClick func()) {
	const label, tip = "刷新", "重新加载"
	if busy {
		b := ui.ButtonBase(c).Size(24, 24).Center().Disabled(true).
			Radius(6).Background(ui.Transparent).Border(1, ui.Transparent)
		b.Label(label).Tooltip(tip)
		b.Children(func() { lobeSpin(c, feedback.SpinProps{CustomSize: 14}) })
		return
	}
	b := action.ActionIcon(c, lucide.RefreshCw(), action.ActionIconProps{
		Size: lobetheme.Small,
	})
	b.Label(label).Tooltip(tip)
	b.OnClick(onClick)
}

// notificationSearchRow 是通知窗口里的关键词搜索：在自己的通知里按内容
// 过滤（接口的 keyword 参数，1–50 字，忽略大小写的包含匹配）。只有点「搜索」
// 或回车才发请求——接口按次计配额，用户还在打字时不该把中间状态发出去。
func (a *app) notificationSearchRow(c *ui.Context, st *tabState) {
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		// field.Input 返回的是内层输入框，借 Box 的 grow 把外层那一行也撑满，
		// 再给输入框本身接上无障碍名与长度上限。
		ui.Box(c).Grow(1).MinWidth(0).Children(func() {
			in := composeInput(c, &st.keywordDraft, field.InputProps{
				Placeholder: "在通知里搜内容（1–50 字）",
				Size:        lobetheme.Small,
				Prefix:      lucide.Search(),
			})
			in.Label("搜索通知内容").MaxLength(notificationKeywordMax)
			in.OnSubmit(func() { a.applyNotificationKeyword(st, st.keywordDraft) })
		})
		// 搜索按钮始终可点：applyNotificationKeyword 会拦掉相同关键词的重复
		// 请求，没必要在列表加载时把它画成淡蓝的禁用态。
		if action.Button(c, "搜索", action.ButtonProps{
			Size: lobetheme.Small, Variant: action.Primary,
		}).Clicked() {
			a.applyNotificationKeyword(st, st.keywordDraft)
		}
		if st.keyword != "" {
			if action.Button(c, "清除搜索", action.ButtonProps{
				Size: lobetheme.Small, Variant: action.Text,
			}).Clicked() {
				a.applyNotificationKeyword(st, "")
			}
		}
	})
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

// notificationFilterRow 用 Lobe 的 Segmented 画分类筛选：选项直接来自
// notificationFilters 的文案（「未读」带上未读数），绑定 st.filter；切换后走
// setNotificationFilter 清掉旧页并按新参数重拉。右端是原生通知开关，用
// Switch 而不是文字按钮，权重明显低于左边的批量动作。
func (a *app) notificationFilterRow(c *ui.Context, st *tabState) {
	options := notificationFilterLabels(a)
	selected := st.filter
	segmented := func() {
		action.Segmented(c, &selected, options, action.SegmentedProps{
			Size: lobetheme.Small, Block: true,
		}).Tooltip(notificationFilterAt(st.filter).Hint)
	}
	if w, _ := c.Size(); w > 0 && w < notifToolbarBreak {
		// 窄窗口：分段条独占一行，原生通知开关落到它下面并靠右，
		// 六个分类的文案因此各自完整。
		ui.Column(c).FillWidth().Gap(4).Children(func() {
			ui.Box(c).FillWidth().Children(segmented)
			ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
				ui.Spacer(c).Grow(1)
				a.notificationNativeToggle(c)
			})
		})
	} else {
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Grow(1).MinWidth(0).Children(segmented)
			a.notificationNativeToggle(c)
		})
	}
	if selected != st.filter {
		a.setNotificationFilter(selected)
	}
}

// notificationFilterLabels 是分段条上的文案：接口只给总未读数，不给各分类的
// 未读细分，所以只在「未读」这一项上带数字，不编造其它分类的计数。
func notificationFilterLabels(a *app) []string {
	labels := make([]string, len(notificationFilters))
	for i := range notificationFilters {
		labels[i] = notificationFilters[i].Label
		if !notificationFilters[i].UnreadOnly || a == nil || a.unread <= 0 {
			continue
		}
		labels[i] = fmt.Sprintf("%s %d", labels[i], a.unread)
	}
	return labels
}

// notificationNativeToggle 是「原生通知」开关。平台不支持时只写一句不可用，
// 不给一个点了没反应的开关；可用时是一个小号 Switch，切换结果落回偏好文件。
func (a *app) notificationNativeToggle(c *ui.Context) {
	tk := lobetheme.TokensOf(c)
	if a.nativeNotifier() == nil {
		display.Text(c, "原生通知不可用", display.TextProps{
			Type: display.TextSecondary, FontSize: 11, Rows: 1,
		})
		return
	}
	on := a.notifPrefs().notificationEnabled()
	ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		display.Text(c, "原生通知", display.TextProps{
			Type: display.TextSecondary, FontSize: tk.FontSizeSM, Rows: 1,
		})
		next := on
		sw := choice.Switch(c, &next, choice.SwitchProps{Size: lobetheme.Small})
		sw.Label("原生通知").Tooltip("系统通知中心里提醒新消息")
		if next != on {
			a.saveNotifyPref(toastNotifications, func() error {
				return a.notifPrefs().setEnabled(next)
			})
		}
	})
}

// notificationPinnedNote 说明「刚标为已读的卡片还留在原位」：未读筛选里
// 已读的条目不会立刻消失，避免正在读的那一条突然被抽走；刷新或切换筛选后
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
		FillWidth().Shrink(0)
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
				Description: "没有找到包含「" + st.keyword + "」的消息。换个关键词，或者清除搜索。",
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
		items := st.items
		st.list.Key = func(i int) any {
			if i >= 0 && i < len(items) {
				return items[i].Key
			}
			return i
		}
		ui.List(c, &st.list, len(items), func(i int) {
			// 每条消息一张卡，卡下留一条缝：卡片随正文撑高，靠间距和描边
			// 分清条目边界。同帖提示只看当前已加载列表里的上一条。
			ui.Column(c).FillWidth().Padding(0, 0, notifCardGap, 0).Children(func() {
				a.notificationCard(c, items[i], notificationSameTarget(items, i))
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

// notificationSameTarget 报告第 i 条与上一条是否指向同一个目标。只做当前
// 已加载列表内的视觉关联：不改顺序、不改分页归属，跨页的同帖不合并。
// 比较时去掉 ?commentId= 这类定位参数，同帖不同楼才认得出是同一处。
func notificationSameTarget(items []Item, i int) bool {
	if i <= 0 || i >= len(items) {
		return false
	}
	prev, cur := items[i-1].Notif, items[i].Notif
	if prev == nil || cur == nil {
		return false
	}
	a := notificationTargetKey(notificationViewOf(prev).TargetURL)
	b := notificationTargetKey(notificationViewOf(cur).TargetURL)
	return a != "" && a == b
}

// notificationTargetKey 是目标的比较键：去掉查询串，只留帖子/文章本身。
func notificationTargetKey(target string) string {
	if i := strings.IndexByte(target, '?'); i >= 0 {
		return target[:i]
	}
	return target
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
	// 刷新时放开「已经问过」的标记：上次没拉到的原评论再试一次，已经拉到的
	// 原文留在缓存里，不会重复请求。
	a.forgetNotificationComments()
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
// 旧消息卡片上的输入框不该继续挂在新列表里。
func resetNotificationQuickReply(st *tabState) {
	if st == nil {
		return
	}
	st.quickReplyOpen = ""
	st.quickReplyDraft = ""
	st.quickReplyFocus = false
}
