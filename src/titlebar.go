package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/action"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	lobetheme "github.com/lobehub/lobe-mygo/pkg/theme"
)

// 自绘标题栏的尺寸。32 DIP 是 Windows 标题栏的常规高度，窗口按钮 46×32
// 也与系统按钮同宽同高，文字和图标因此不会被压扁、裁切或挤在一起。标题栏
// 横跨窗口顶端，侧边栏从它下沿开始。
const (
	titleBarHeight   = 32
	titleButtonWidth = 46
	// titleBarControlsWidth 是标题栏右侧窗口区至少占的宽度（DIP）：通知铃铛 +
	// 间距 + 三枚窗口按钮。整页缩放会缩小窗口的逻辑宽度，这一段不能被压窄，
	// 否则最小化 / 最大化 / 关闭按钮会被挤出窗口，点了也没反应。
	titleBarControlsWidth = titleBarHeight + 10 + 3*titleButtonWidth
	// titleGlyphHalf 是窗口按钮里矢量图标的半边长（DIP），10×10 的图标在
	// 32 DIP 高的按钮里比例合适，也不会被按钮边缘裁切。
	titleGlyphHalf = 5
	// titleSearchInsetY 是标题栏搜索框上下留出的边距（DIP）：矮一圈后居中
	// 悬浮，四周更透气。
	titleSearchInsetY = 5
	// titleSearchIconInset 是闪电图标连同左右内边距、间距占的宽度（7 +
	// 15 + 4）。提示文字要落在图标右边的文字区：居中的 hint 以它为左界，
	// 聚焦时的左对齐占位文案从它开始，都与输入内容对齐。
	titleSearchIconInset = 26
	// titleSearchWidthRatio 是标题栏搜索框宽度占窗口宽度的比例：窗口越宽，
	// 输入框越长，既不在窄窗口里挤到通知铃铛，也不在大窗口里显得局促。
	titleSearchWidthRatio = 0.24
	// 宽度的上下限：下限要放得下居中的提示文案加左右内边距，上限免得
	// 盖住标题栏大半条。
	titleSearchWidthMin = 240
	titleSearchWidthMax = 420
	// titleSearchHint 是输入框为空时显示的居中提示文案。它是一层覆盖在
	// 输入框上的文字，不用输入框自带 Placeholder：那个提示跟着输入内容
	// 左对齐，而这里要让 hint 居中、用户输入仍从左边开始。
	titleSearchHint = "命令面板"
)

// titleSearchWidthFor 按窗口宽度算出本帧搜索框的宽度，上下限之间线性缩放。
func titleSearchWidthFor(winW float32) float32 {
	w := winW * titleSearchWidthRatio
	if w < titleSearchWidthMin {
		return titleSearchWidthMin
	}
	if w > titleSearchWidthMax {
		return titleSearchWidthMax
	}
	return w
}

// titleBarHeightFor 是本帧标题栏的实际高度：系统按钮占位更高时跟着它走，
// 至少 32 DIP。标题栏横跨整个窗口，下面的左右两栏从它下沿开始。
func titleBarHeightFor(c *ui.Context) float32 {
	h := float32(titleBarHeight)
	if bar := c.TitleBar(); bar.Height > h {
		h = bar.Height
	}
	return h
}

// titleBar 是完全自绘的顶部标题栏：可拖拽移动窗口（双击最大化）。折叠开关在
// 最左端，搜索输入框居中在整扇窗口的水平中线上，通知铃铛 / 账号标识与自绘的
// 最小化 / 最大化·还原 / 关闭按钮贴在右端；系统标题栏与系统按钮已由
// TitleBarHidden + HideWindowButtons 隐藏。
//
// 标题栏横跨整个窗口顶端，底色与页面一致；下面才是左右两栏，横向只有它底下
// 一条分割线，两栏之间另有一条竖线。搜索框居中靠左、右两段等宽伸缩实现，
// 与窗口宽度无关，因此拖动改变窗口大小时它始终停在中线上。
func (a *app) titleBar(c *ui.Context) {
	t := c.Theme()
	// bar 是系统窗口按钮占用的区域，HideWindowButtons 下为零。保留这段
	// 计算，将来若改回系统按钮，标题栏仍然给它们让出位置。
	bar := c.TitleBar()
	h := titleBarHeightFor(c)
	winW, _ := c.Size()
	searchW := titleSearchWidthFor(winW)
	ui.Row(c).Height(h).FillWidth().AlignItems(ui.Stretch).
		Padding(0, 0, 0, bar.Left).Background(t.Background).DragWindow().Children(func() {
		// 左段：折叠开关。侧边栏头部已去掉，开关收在标题栏最左侧，与下面
		// 侧边栏的图标轨同在 32 DIP 竖中线上。它和右段 Grow(1) 等宽，把中间
		// 的搜索框顶到窗口正中。
		ui.Row(c).Grow(1).MinWidth(0).Padding(0, 0, 0, 16).
			AlignItems(ui.Center).Children(func() {
			a.titleBarSidebarToggle(c)
		})
		// 中段：品牌名的位置换成输入框：点一下就展开命令面板（默认「命令」
		// 模式），切到「搜索」才是搜索窗口入口。前导图标用闪电，有内容时
		// 右侧出现一键清空按钮（见 titleSearchField）。
		if a.search == nil {
			a.search = newSearchState()
		}
		q := a.palette.text
		// 中段可缩：缩放后窗口逻辑宽度变小，先让搜索框让位给右侧窗口按钮。
		ui.Column(c).Width(searchW).Height(h).Shrink(1).MinWidth(0).
			AlignItems(ui.Stretch).Justify(ui.Center).Children(func() {
			inputFocused := a.palette.input.Focused(c)
			in, box := a.titleSearchField(c, searchW, titleBarHeight-2*titleSearchInsetY)
			in.Bind(&a.palette.input).FocusBind(&a.palette.focusTarget, 1)
			if a.palette.blurPending {
				box.Focus()
				a.palette.blurPending = false
			}
			// 点输入框或聚焦时展开面板；焦点离开（切窗口、Tab 到别的控件）
			// 或点到面板外时收起。FocusLeft / PressedOutside 都把挂在输入框
			// 上的面板算作「还在里面」，点面板里的模式按钮/命令不会误关。
			// 面板关闭时 mygo 会把焦点还给锚点，那不是用户重新点进来，靠
			// suppressOpen 忽略这一次，避免「关了又立刻弹回来」。
			if box.PressedInside() {
				a.palette.open = true
				a.palette.suppressOpen = false
			}
			if inputFocused && !a.palette.wasFocused && !a.palette.suppressOpen {
				a.palette.open = true
			}
			if box.FocusLeft() || box.PressedOutside() {
				// 只有面板本来开着、这次是把它关掉时才移走焦点；面板本来就关着
				// 的时候，点详情评论框等控件不能把它们的焦点抢过来。
				if a.palette.open {
					a.palette.blurPending = true
				}
				a.palette.open = false
				a.palette.suppressOpen = true
			}
			a.palette.wasFocused = inputFocused
			// 输入一变回到第一项，清空则回到默认命令模式。
			in.OnChange(func() {
				a.palette.selected = 0
				if a.palette.text == "" {
					a.palette.mode = paletteModeCommands
				}
			})
			in.OnShortcut(0, ui.KeyDown, func() { a.paletteMove(q, 1) })
			in.OnShortcut(0, ui.KeyUp, func() { a.paletteMove(q, -1) })
			// Esc 有内容时清空输入，OnChange 据此回到默认命令模式；面板留着。
			in.OnShortcut(0, ui.KeyEscape, func() {
				if a.palette.text != "" {
					a.palette.text = ""
				}
			})
			in.OnSubmit(func() { a.paletteRun(q) })
			// 空输入时的提示。面板展开时用左对齐的占位文案，落在图标右边的
			// 文字区，与真正输入的内容同一位置；收起后改成居中的 hint。以面板
			// 开合为准而不是输入框聚焦：点窗外会先关面板，但 mygo 未必把输入
			// 框的焦点一起挪走，用聚焦判断会让占位文案赖着不走。IgnoreInput
			// 让点击透到下面的输入框，不会挡住聚焦与命令面板。
			if q == "" {
				if a.palette.open {
					ui.Row(c).Absolute().Left(titleSearchIconInset).Right(0).Top(0).Bottom(0).
						IgnoreInput(true).Children(func() {
						ui.Text(c, titleSearchPlaceholder).TextColor(t.TextMuted).SingleLine()
					})
				} else {
					ui.Row(c).Absolute().Left(titleSearchIconInset).Right(0).Top(0).Bottom(0).
						Center().IgnoreInput(true).Children(func() {
						ui.Text(c, titleSearchHint).TextColor(t.TextMuted).SingleLine()
					})
				}
			}
			if a.palette.open {
				a.commandPalette(c, box, q)
			}
		})
		// 右段：通知铃铛、账号标识与自绘窗口按钮，贴窗口右缘；与左段等宽
		// 伸缩。金币、盲盒、「我的」与退出登录都收在账号标识的气泡里；
		// 设置与未登录时的登录 / 注册留在侧边栏底部。
		ui.Row(c).Grow(1).MinWidth(titleBarControlsWidth).Justify(ui.End).AlignItems(ui.Stretch).Children(func() {
			// 铃铛与账号标识可缩：空间不够时先让窗口按钮保住可点尺寸。
			ui.Row(c).AlignItems(ui.Center).Gap(10).Padding(0, 10, 0, 0).Shrink(1).MinWidth(0).Children(func() {
				// 更新按钮：检查中发现新版本、下载进度与「重启更新」都收在这里。
				a.titleBarUpdateButton(c)
				// 通知铃铛：未读数叠在铃铛右下角，点开独立窗口（不再是侧边栏页面）。
				a.notificationBell(c)
				if a.auth.loggedIn() {
					// 头像 + 昵称是账号菜单的锚点：点一下弹出气泡，签到、金币、
					// 潘多拉、「我的」与退出登录都在气泡里选。标题栏不写
					// 「已登录」，也不放退出按钮：登录后才有的账号操作都由
					// 这颗锚点带出来。
					a.profileTag(c, a.auth.username())
				}
			})
			titleBarButton(c, titleMinimize, "最小化", func() {
				if a.win != nil {
					a.win.Minimize()
				}
			})
			titleMaximizeButton(c, a.win)
			titleBarButton(c, titleClose, "关闭", func() {
				if a.win != nil {
					a.win.Close()
				}
			})
		})
	})
}

// titleBarSidebarToggle 是标题栏最左侧的侧边栏折叠开关。侧边栏头部那一行已
// 去掉，开关搬到这里，因此整扇窗口只留标题栏底下一条横向分割线；无障碍名与
// tooltip 沿用原侧边栏开关，读屏和测试都按「展开/折叠侧边栏」找到它。
func (a *app) titleBarSidebarToggle(c *ui.Context) {
	name := "展开侧边栏"
	icon := lucide.PanelLeftOpen()
	if a.navExpanded {
		name = "折叠侧边栏"
		icon = lucide.PanelLeftClose()
	}
	b := action.StyleActionIcon(c, ui.ButtonBase(c), icon, action.ActionIconProps{
		BlockSize: titleBarHeight, GlyphSize: 16,
	})
	b.Label(name).Tooltip(name)
	if b.Clicked() {
		a.navExpanded = !a.navExpanded
	}
}

// titleGlyph 是窗口按钮上要画的图形。
type titleGlyph int

const (
	titleMinimize titleGlyph = iota
	titleMaximize
	titleRestore // 已最大化时显示的「还原」
	titleClose
)

// titleBarButton 画一个窗口按钮（主窗口与各个账号/附属窗口共用同一套画法）。
// 图形用矢量线条绘制，不依赖字体里的字符：「– / □ / ▢ / ✕」这类符号在不同
// 字体下大小不一，有的字体还缺字，最大化之后会显示成空白或豆腐块，正是
// 标题栏「显示不正常」的来源。
func titleBarButton(c *ui.Context, g titleGlyph, label string, onClick func()) {
	t := c.Theme()
	tk := lobetheme.TokensOf(c)
	// 显式给高度：按钮本体只设了宽度，过去靠父行的 AlignItems(Stretch) 撑出
	// 高度。详情窗口把这几个按钮套在一层居中、没定高的 Row 里，没有可撑的
	// 父级，Box 就塌成 0 高，点了没反应。把高度写进按钮自己，谁都能直接用。
	b := ui.Box(c).Width(titleButtonWidth).Height(titleBarHeight).Shrink(0).Background(ui.Transparent)
	ink := t.Text
	if b.Hovered() {
		if g == titleClose {
			b.Background(tk.Error) // 关闭：Lobe 错误色红底白叉
			ink = tk.White
		} else {
			b.Background(t.SurfaceHover)
		}
	}
	b.Draw(func(p *ui.Painter, r ui.Rect) {
		// r 是窗口坐标里的按钮矩形，图形要相对 r 偏移来画。
		cx, cy := r.X+r.W/2, r.Y+r.H/2
		half, step := float32(titleGlyphHalf), float32(2) // 图标约 12×12 DIP
		switch g {
		case titleMinimize:
			p.Line(cx-half, cy+0.5, cx+half, cy+0.5, 1, ink)
		case titleMaximize:
			p.Stroke(ui.Rect{X: cx - half, Y: cy - half, W: 2 * half, H: 2 * half}, ink, 0, 1)
		case titleRestore:
			// 前面的方框，加上后面方框露出的上边和右边。错位距离随图标
			// 一起缩放，放大后两个方框仍然是叠在一起的「还原」形。
			front := 2*half - step
			p.Stroke(ui.Rect{X: cx - half, Y: cy - half + step, W: front, H: front}, ink, 0, 1)
			p.Line(cx-half+step, cy-half, cx+half, cy-half, 1, ink)
			p.Line(cx+half, cy-half, cx+half, cy+half-step, 1, ink)
		case titleClose:
			p.StrokePolyline([][2]float32{{cx - half, cy - half}, {cx + half, cy + half}}, 1, ink)
			p.StrokePolyline([][2]float32{{cx + half, cy - half}, {cx - half, cy + half}}, 1, ink)
		}
	})
	b.Label(label).Tooltip(label).OnClick(onClick)
}

// titleMaximizeButton 画标题栏的「最大化 / 还原」按钮：按窗口此刻的状态切
// 图形、无障碍名与提示，点一下翻转。主窗口与详情窗口共用这一份，状态变化时
// 窗口尺寸跟着变，mygo 会重画标题栏，图标也随之切换。
func titleMaximizeButton(c *ui.Context, win *mygo.Window) {
	if win != nil && win.IsMaximized() {
		titleBarButton(c, titleRestore, "还原", func() { win.ToggleMaximize() })
		return
	}
	titleBarButton(c, titleMaximize, "最大化", func() {
		if win != nil {
			win.ToggleMaximize()
		}
	})
}
