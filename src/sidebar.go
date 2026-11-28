package main

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/feedback"
	"github.com/lobehub/lobe-mygo/pkg/layout"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	lobeoverlay "github.com/lobehub/lobe-mygo/pkg/overlay"
	lobetheme "github.com/lobehub/lobe-mygo/pkg/theme"
)

// feedMaxWidth 是正文栏的最大宽度：窗口再宽，一行文字也不超过 760 DIP，
// 剩下的空间平均留白，阅读视线不必横向来回扫。
const feedMaxWidth float32 = 760

// navSidebarWidth 是正文居中计算用的导航轨折叠宽度。Lobe DraggableSideNav
// 折叠后是 64 DIP（MinWidth），展开宽度由 navWidth 决定。
const navSidebarWidth = 64
const navRailWidth float32 = 64

// navListInset 是展开态列表在 Compact 行内边距（8）之外再留的左侧空白，让
// 展开后的图标与折叠态图标轨（以及左上角开关）的中心严格对齐在 32 DIP：
// 8 + 16 = 24 是图标左缘，加半个 16 的图标宽正好落在 32。折叠进度插值时，
// List 自身的居中留白与本值此消彼长，图标不会在展开/收起过程中横跳。
const navListInset float32 = 16

// sidebarListInset 随折叠进度收回展开态的额外左留白，让行滑进图标轨时不错位。
func sidebarListInset(nav layout.SideNavState) float32 {
	return (1 - min(max(nav.Collapse, 0), 1)) * navListInset
}

// 侧边栏内边距。侧边栏在标题栏下方：上半的导航列表距标题栏下沿留出 8 DIP，
// 下半的底部列表上边留 8、下边留 10，两头都不贴边。左右仍留 16，展开态与列表
// 对齐，折叠态归零，保证图标轨仍居中在 32 DIP。
const (
	sidebarInsetX            float32 = 16
	sidebarNavInsetTop       float32 = 8
	sidebarFooterInsetTop    float32 = 8
	sidebarFooterInsetBottom float32 = 10
)

// sidebarFont 是元信息用的等宽字体：小字号下数字与时序排得整齐，
// 和无衬线字体形成两层质感。
const sidebarFont = "monospace"

// sidebar 是 Lobe 风格的可展开侧边栏：layout.DraggableSideNav 提供拖拽调宽，
// 展开/折叠只走标题栏最左侧那一个开关（见 titleBarSidebarToggle），侧边栏自己
// 不再占一行头部，接缝与底部列表也不画重复的开关。内容与 Lobe 的 display.List
// 配套——把 nav.Collapse / nav.RailWidth 交给 List，收起时行缩成图标方块，
// 展开时显示文字。首行图标与标题栏开关同高，两栏之间只留标题栏底下那一条
// 横向分割线。
func (a *app) sidebar(c *ui.Context) {
	layout.DraggableSideNav(c, &a.navWidth, &a.navExpanded, layout.DraggableSideNavProps{
		MinWidth:        navRailWidth,
		MaxWidth:        280,
		NoHandle:        true,
		HighlightHandle: true,
		Footer: func(nav layout.SideNavState) {
			a.sidebarFooterList(c, nav)
		},
	}, func(nav layout.SideNavState) {
		a.sidebarNavList(c, nav)
	})
}

// navBadgeCount 是侧边栏导航项的 Lobe 红点计数。草稿箱读内存 store，稍后再看
// 读当前账号的待读清单，浏览页读接口带回来的分区未读数（见 section_unread.go）；
// 其余导航项不挂角标。返回 0 时 Badge 自动隐藏。
func (a *app) navBadgeCount(key string) int {
	switch key {
	case "drafts":
		if a.drafts != nil {
			return a.drafts.count()
		}
		return 0
	case "watchlater":
		return a.watchLaterCount()
	}
	if idx, ok := tabIndexFromID(key); ok {
		return a.tabUnreadCount(idx)
	}
	return 0
}

// 折叠图标轨里 ActionIcon 的方块与图标尺寸。角标要贴着图标画，不能落在带内边距
// 的按钮角上：方块比图标大一圈，两者差的一半就是角标从按钮角往图标角的内缩量。
const (
	sidebarRailButtonSize float32 = 32
	sidebarRailGlyphSize  float32 = 16
	navBadgeInset                 = (sidebarRailButtonSize - sidebarRailGlyphSize) / 2
)

// navBadgeDrop 是角标 pill 相对图标顶边的下移量。Lobe 默认把 pill 中心钉在
// 内容顶边，16 的小图标上就像悬在图标上方、贴着上一行。
const navBadgeDrop float32 = 5

// navBadge 在折叠图标轨上画计数角标，用的是 Lobe 的 feedback.Badge。Badge 固定
// 把 pill 钉在内容的右上角，而这里的内容是带内边距的 32x32 按钮，直接包按钮会
// 让 pill 落在按钮角上。所以给 Badge 一个与图标同大的透明内容块，再整层绝对
// 定位到图标位置，pill 就贴着图标的右上角。底色取 Lobe 的 Idle 灰（Badge 的
// 默认状态色 TextQuaternary），不用错误红，也不引入品牌色。
func navBadge(c *ui.Context, count int, build func()) ui.Element {
	tk := lobetheme.TokensOf(c)
	bg := tk.TextQuaternary
	root := ui.Box(c).AlignSelf(ui.Start).Shrink(0)
	root.Children(func() {
		build()
		feedback.Badge(c, feedback.BadgeProps{Count: count, Small: true, Color: bg}, func() {
			ui.Box(c).Size(sidebarRailGlyphSize, sidebarRailGlyphSize)
		}).Absolute().Right(navBadgeInset).Top(navBadgeDrop + navBadgeInset).IgnoreInput(true)
	})
	return root
}

// sidebarNavList 展开时用 Lobe display.List 画带文字的导航行，左侧留出
// navListInset；折叠时换成 sidebarRail 的图标轨，指针停留有 tooltip。
func (a *app) sidebarNavList(c *ui.Context, nav layout.SideNavState) {
	items := a.sidebarNavItems()
	// 展开态数值走 Lobe List 的 Extra 槽位，落在行的右端；角标只在折叠的
	// 图标轨上出现，避免展开行里图标再挂一枚 pill 显得拥挤。
	for i := range items {
		if count := a.navBadgeCount(items[i].Key); count > 0 {
			items[i].Extra = strconv.Itoa(count)
		}
	}
	if !nav.Expanded {
		// 折叠态图标轨居中靠左右零内边距，这里只补顶部留白，别把图标推离轨中线。
		ui.Column(c).Padding(sidebarNavInsetTop, 0, 0, 0).Children(func() {
			sidebarRail(c, items, a.navSel, a.handleSidebarNavItem, a.navBadgeCount)
			a.sidebarNodeRail(c)
		})
		return
	}
	ui.Column(c).Padding(sidebarNavInsetTop, 0, 0, sidebarListInset(nav)).Children(func() {
		clicked := display.List(c, display.ListProps{
			Items:     items,
			Active:    a.navSel,
			Compact:   true,
			Collapse:  nav.Collapse,
			RailWidth: nav.RailWidth,
		})
		if clicked != "" {
			a.handleSidebarNavItem(clicked)
		}
		a.sidebarNodeSection(c, nav)
	})
}

// handleSidebarNavItem 分发导航列表的点击：t<n> 是浏览页切换，其余（草稿箱、
// 稍后再看、评分榜）都是主窗口内嵌页，走底部入口共用的动作分发。折叠图标轨
// 与展开列表都走这里。
func (a *app) handleSidebarNavItem(key string) {
	if idx, ok := tabIndexFromID(key); ok {
		a.selectTab(idx)
		return
	}
	a.handleSidebarAction(key)
}

// sidebarRail 把折叠态的导航画成 Lobe ActionIcon 图标轨：保留 ActionIcon 的
// 外观与状态，再用 Lobe 的 overlay.Tooltip 把名字浮在图标右侧，指针停留或
// 键盘聚焦都能看到，无障碍描述也是同一个名字。badgeCount 给出某项的小红点
// 计数，传 nil 表示这一轨没有角标（例如底部入口）。
func sidebarRail(c *ui.Context, items []display.ListItem, active string, onSelect func(string), badgeCount func(string) int) {
	tk := lobetheme.TokensOf(c)
	ui.Column(c).Gap(2).AlignItems(ui.Center).AlignSelf(ui.Stretch).Children(func() {
		for _, it := range items {
			if it.Divider {
				// 自定义导航项里没有内部分组线；节点分组与底部入口另有
				// 分隔线。保留这里的绘制，兼容仍带 Divider 的其它列表。
				ui.Box(c).Height(1).Margin(4, 8).AlignSelf(ui.Stretch).
					Background(tk.BorderSecondary)
				continue
			}
			count := 0
			if badgeCount != nil {
				count = badgeCount(it.Key)
			}
			build := func() {
				b := action.StyleActionIcon(c, ui.ButtonBase(c), it.Icon, action.ActionIconProps{
					Active:    it.Key == active,
					BlockSize: sidebarRailButtonSize,
					GlyphSize: sidebarRailGlyphSize,
				})
				b.Label(it.Label)
				lobeoverlay.Tooltip(c, b, it.Label, lobeoverlay.TooltipProps{Placement: lobeoverlay.Right})
				if b.Clicked() {
					onSelect(it.Key)
				}
			}
			if count > 0 {
				// Badge 自己把根元素设成 AlignSelf(Start)，这里改回居中，
				// 免得带角标的两项在图标轨里向左跑偏。
				navBadge(c, count, build).AlignSelf(ui.Center)
			} else {
				build()
			}
		}
	})
}

// selectTab 是导航项一次点击的完整处理：点当前页再刷新一次，点别的页先切
// 选中、再按登录要求决定弹授权还是重新拉首屏。三种入口都会重新请求对应
// 接口，请求交给 sidebarRefresh 做防抖 + 节流；选中状态本身仍然立即更新，
// 连续点击时列表数据以最后一次为准。
//
// 主页图标是个例外：还挂着节点筛选时点它，不只是刷新当前列表，而是清掉
// 筛选回到默认列表重新拉首屏。侧边栏自定义节点的高亮读的是同一个筛选，
// 随之熄灭，选中的仍是刚点过的主页图标。
func (a *app) selectTab(idx int) {
	if idx < 0 || idx >= len(a.tabs) {
		return
	}
	// 草稿页的侧边栏仍然可见：点任意浏览页（包括当前已选中的那一项）都要能回来。
	a.pageName = "list"
	a.navSel = tabID(idx)
	if idx == 0 && !a.homeFilter().isAll() {
		a.tab = 0
		a.navSel = tabID(0)
		a.pageName = "list"
		// 筛选与侧边栏高亮立即复位；这一页的重新请求走防抖 + 节流队列。
		a.applyHomeFilter(allNodes())
		a.scheduleSidebarRefresh(func() { a.load(0, 1) })
		if a.tab != a.lastTab {
			a.lastTab = a.tab
			a.status = ""
		}
		return
	}
	if idx == a.tab {
		a.reclickTab(idx)
		return
	}
	a.tab = idx
	a.navSel = tabID(idx)
	if spec := tabSpecs[idx]; spec.NeedsAuth && !a.auth.loggedIn() {
		a.requestLogin("「" + spec.Label + "」需要登录 2Libra 后才能查看。")
	} else {
		// 切页必须重新拉对应接口：已加载的页走后台静默刷新，保留多页
		// 与滚动位置。请求排进队列，由防抖 + 节流控制频率。
		a.scheduleSidebarRefresh(func() { a.refreshTabSilently(idx) })
	}
	if a.tab != a.lastTab {
		a.lastTab = a.tab
		a.status = ""
	}
}

// sidebarFooterItems 是底部常驻入口的数据：设置/关于，未登录时再加登录
// 与注册。账号入口已移除，账号操作收在标题栏账号菜单的气泡里，外观三档也在
// 设置窗口的「外观」页，侧边栏不再单独占这些行。评分榜入口在导航列表「动态」
// 之后（见 sidebarNavItems），和草稿箱、稍后再看一样是内嵌页，不在这里。
func (a *app) sidebarFooterItems() []display.ListItem {
	items := []display.ListItem{
		{Key: "settings", Label: "设置", Icon: lucide.Settings()},
		{Key: "about", Label: "关于", Icon: lucide.Info()},
	}
	switch {
	case a.loginPending:
		items = append(items,
			display.ListItem{Key: "wait", Label: "等待浏览器授权", Icon: lucide.LoaderCircle()},
			display.ListItem{Key: "cancel", Label: "取消登录", Icon: lucide.X()},
		)
	case !a.auth.loggedIn():
		items = append(items,
			display.ListItem{Key: "login", Label: "登录 2Libra", Icon: lucide.LogIn()},
			display.ListItem{Key: "signup", Label: "注册", Icon: lucide.UserRound()},
		)
	}
	return items
}

// sidebarFooterList 展开时用 display.List 画底部入口并留出左侧空白；折叠时
// 换成带 tooltip 的 ActionIcon 图标轨，点击仍走同一处 handleSidebarAction。
// 上下各留一点呼吸空间：左右与导航列表同为 16，最后一项距底缘留出 10 DIP，
// 不再贴着窗口底边。
func (a *app) sidebarFooterList(c *ui.Context, nav layout.SideNavState) {
	items := a.sidebarFooterItems()
	if !nav.Expanded {
		// 折叠态图标轨居中靠左右零内边距，这里只补底部留白，别把图标推离轨中线。
		ui.Column(c).Padding(0, 0, sidebarFooterInsetBottom, 0).Children(func() {
			sidebarRail(c, items, "", a.handleSidebarAction, nil)
		})
		return
	}
	ui.Column(c).Padding(sidebarFooterInsetTop, sidebarListInset(nav), sidebarFooterInsetBottom, sidebarListInset(nav)).Children(func() {
		clicked := display.List(c, display.ListProps{
			Items:     items,
			Compact:   true,
			Collapse:  nav.Collapse,
			RailWidth: nav.RailWidth,
		})
		a.handleSidebarAction(clicked)
	})
}

// handleSidebarAction 分发底部 List 的点击 key。
func (a *app) handleSidebarAction(key string) {
	switch key {
	case "":
		return
	case "settings":
		a.showSettings()
	case "about":
		a.showAbout()
	case "scores":
		a.showScores()
	case "drafts":
		a.showDrafts()
	case "watchlater":
		a.showWatchLater()
	case "wait":
		a.pageName = "login"
	case "cancel":
		a.cancelLogin()
	case "login":
		a.startLogin()
	case "signup":
		a.openSignup()
	}
}

// tabIndexFromID 把导航项 id（"t"+序号）映射回 tab 序号。
func tabIndexFromID(id string) (int, bool) {
	if len(id) < 2 || id[0] != 't' {
		return 0, false
	}
	n, err := strconv.Atoi(id[1:])
	if err != nil || n < 0 || n >= len(tabSpecs) {
		return 0, false
	}
	return n, true
}
