package main

import "github.com/egoist/mygo/ui"

func (a *app) view(c *ui.Context) {
	// 外观按「跟随系统 / 浅色 / 深色」逐帧决定。SetTheme 只作用于当前帧，
	// 每帧从系统主题重置，所以要在建树前先定主题、再取根背景：否则跟随时
	// 根背景还是旧主题的底色，会在页面边缘露出一圈不协调的颜色。
	a.applyTheme(c)
	t := c.Theme()
	a.srv = c.Services()
	c.Root().Background(t.Background)
	// 操作结果以 toast 显示：主窗口、登录页与详情页都走这里。
	defer a.drainToasts(c, a.mainClaimsToasts)
	// 帧尾算草稿指纹：输入必然触发重建，非键入改动（表情、图片、选节点）也能捕捉到。
	defer a.draftTick()
	// 命令快捷键是窗口级的：在标题栏、列表或正文里按都能触发。放在建树前，
	// 让这一帧注册的处理器覆盖整个窗口。
	a.bindCommandShortcuts(c)

	switch a.pageName {
	case "login":
		a.loginView(c)
		a.dialogs(c)
		return
	case "detail":
		a.detailView(c, true)
		a.dialogs(c)
		return
	}

	// 标题栏横跨整个窗口顶端，下面才是左右两栏：左侧导航栏、右侧正文。
	// 横向只有标题栏底下这一条分割线，竖线只出现在两栏之间。
	ui.Column(c).Fill().Children(func() {
		a.titleBar(c)
		ui.Divider(c)
		ui.Row(c).Grow(1).MinHeight(0).Children(func() {
			a.sidebar(c)
			ui.Divider(c)
			// 右侧内容区：信息流、草稿箱、稍后再看与评分榜共用标题栏和
			// 侧边栏，只换这一块。后三页不是信息流，不画右下角的 FAB 列
			// （那里没有可刷新、可发帖的列表）。
			ui.Column(c).Grow(1).MinWidth(0).FillHeight().MinHeight(0).Children(func() {
				// 自动签到的成功提示放在内容顶部：一条绿色 Alert 比底部一闪
				// 而过的 toast 明显，点关闭或到点后收起。
				a.autoSignAlert(c)
				switch a.pageName {
				case "drafts":
					a.draftsBody(c)
				case "watchlater":
					a.watchLaterPage(c)
				case "scores":
					a.scoresPage(c)
				default:
					a.body(c)
					a.listFabs(c)
				}
			})
		})
	})
	// 非信息流页没有主列表要拉，跳过 ensureLoaded，别白白发请求、占限流额度。
	switch a.pageName {
	case "drafts", "watchlater", "scores":
	default:
		a.ensureLoaded()
	}
	a.dialogs(c)
}

// dialogs 画出全局授权弹窗与关闭询问，并补开还在等图片的预览。列表页、登录
// 回退页与详情页共用，放在内容之后叠在最上层。预览本身是一扇独立窗口，不画
// 在这里；这里只负责在图片到位后把它打开（见 viewerTick）。
func (a *app) dialogs(c *ui.Context) {
	a.viewerTick()
	// 抽卡弹窗先画：抽卡缺权限时授权框后画、叠在它上面，关掉授权还能回来。
	a.pandoraDialog(c)
	a.nodeEditorDialog(c)
	a.draftsClearDialog(c)
	a.closePromptDialog(c)
	// 首次启动声明放最后，盖在其它弹窗之上；确认后本进程不再画。
	a.disclaimerDialog(c)
	// 授权提示保持在其它弹窗之上。
	a.offlineDialog(c)
	a.authDialogFor(c, toastMain)
}
