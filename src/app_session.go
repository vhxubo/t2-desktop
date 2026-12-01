package main

func (a *app) onAuthChanged(err error) {
	a.loginPending = false
	// 登录状态变化时，上一次会话排队的侧边栏刷新不再有意义。
	a.sidebarRefresh.cancel()
	// 内容屏蔽名单与会话绑定：退出后整体重建，登录成功则后台拉一次最新名单。
	a.resetContentFilter()
	if a.autoLoad && a.auth != nil && a.auth.loggedIn() {
		a.ensureContentFilter(false)
	}
	// 资料菜单属于当前会话：登录、退出、重新授权都先把它收起。
	a.profileMenuOpen = false
	// 标题栏带着昵称：登录、退出、重新授权后都要跟着变。
	if a.win != nil {
		a.win.SetTitle(a.windowTitle())
	}
	switch {
	case err != nil:
		a.loginMsg = friendlyError(err)
		a.status = a.loginMsg
		if !a.authGate.open {
			a.pageName = "login"
		}
	case a.auth.loggedIn():
		a.loginMsg = "已登录"
		if name := a.auth.username(); name != "" {
			a.loginMsg += " · " + name
		}
		a.status = a.auth.verifyStatus()
		if a.status == "" {
			a.status = "登录成功"
		}
		if a.pageName == "login" {
			a.pageName = "list"
		}
		a.ensureAvatar()
	default:
		// 退出登录也会走 onChange(nil)：不能把它当成一次登录成功。
		a.loginMsg = "已退出登录"
		a.status = ""
		// 之前没等到授权的调用不再属于当前会话。
		a.authGate = authGate{}
	}
	// 私人 tab 的缓存与登录态绑定，一律丢弃后按需重新拉取。
	for i, s := range tabSpecs {
		if s.NeedsAuth {
			a.tabs[i] = &tabState{}
		}
	}
	// 金币页同样绑定当前会话；授权补上的 read:economy 也从这个空状态重新
	// 发起请求，不会沿用授权前的空结果。
	a.coins = newCoinState()
	// 潘多拉状态在重新授权时要保留：用户可能要重新点重抽，需要还拿着原来的
	// box_instance_id。退出才整体丢弃；
	// 保留时把「已加载」标成过期，弹窗下一帧会重读今日状态。
	switch {
	case !a.auth.loggedIn(), a.pandora == nil:
		a.pandora = newPandoraState()
	case a.pandora.owner != "" && a.auth.username() != "" &&
		a.pandora.owner != a.auth.username():
		a.pandora = newPandoraState()
	default:
		a.pandora.loaded = false
		a.pandora.wait = false
		a.pandora.err = ""
		a.pandora.busy = ""
		// 重新授权后令牌可能变了，报价要重新查一次。
		a.pandora.extend.confirm = false
		a.pandora.extend.queriedFor = ""
	}
	// 「我的」窗口里的资料与列表随会话变化：退出后一律丢弃，下次打开时按
	// 新的登录态重新拉取。
	a.profile = newProfileState()
	// 评论框的状态栏读的是徽章与佩戴状态：重新授权后按新令牌重新读一次，
	// 退出则整体丢弃。
	a.commentCost = newCommentCostState()
	// 授权状态变了，之前因缺权限停住的 tab 可以重新拉取。
	for _, st := range a.tabs {
		st.authWait = false
	}
	if !a.auth.loggedIn() && tabSpecs[a.tab].NeedsAuth {
		a.tab = 0
		a.lastTab = 0
		a.navSel = tabID(0)
	}
	if a.auth.loggedIn() {
		a.resetFollowsUnread()
		a.refreshUnread()
		a.startNotificationWatch()
		// 关注流的未读角标登录后重新读一次。
		a.refreshFollowsUnread()
		// 潘多拉入口也静默读一次今日状态：首页标题栏要能直接显示抽中的
		// 事件名，不必先打开潘多拉弹窗。
		a.loadPandoraEntry()
		// 官方图床只对 Pro 会员与守护者开放：登录后就把权限读回来，别等用户拖
		// 图片时才提示「还没确认」。
		a.refreshProStatus(true)
	} else {
		a.stopNotificationWatch()
		// 通知窗口只展示登录后的消息：退出后立即关掉，别留旧内容。
		a.closeNotificationWindow()
		// 「我的」窗口展示的是个人资料与列表，同样随退出关掉。
		a.closeProfileWindow()
		// 金币窗口与标题栏金币数随退出关掉。
		a.stopCoinTagWatch()
		a.closeCoinWindow()
		// 潘多拉弹窗展示盲盒与抽奖结果，退出后一并关掉。
		a.closePandora()
		// 草稿在退出前同步落盘，下次访问按需重新载入。
		a.flushDrafts()
		a.clearLiveDrafts()
		a.stopDraftTimer()
		// 发帖窗口退出后一并关掉并丢弃。
		a.closeComposeWindow()
		a.compose = nil
		// 独立写评论窗口也一样：退出后没有可发的身份，草稿留在页面状态里，
		// 窗口收起来。
		a.closeReplyWindow()
		// 编辑窗口退出后一并关掉并丢弃。
		a.closeEditWindow()
		// 关注与粉丝名单、关注流未读角标都随退出清掉。
		a.closeFollowsWindow()
		a.follows = nil
		a.resetFollowsUnread()
		a.unread = 0
		a.unreadLoading = false
		a.sectionUnread = notificationUnreadCounts{}
		a.notifSeen = nil
		a.notifBaseline = false
		// 退出后系统里可能还留着通知，不再解析它的点击目标。
		a.noticeTargets = nil
	}
	// 资料卡上的关注状态与「是不是我」都跟着登录态走，变化后重新读一次
	// （窗口没开时是空操作）。
	a.refreshUserCardForAuth()
	// 搜索窗口里的「收藏」结果随退出清掉，关键词与类型保留。窗口本身留着：
	// 搜索结果大多是公开内容。
	a.resetSearchResults()
	a.ensureLoaded()
	// 授权成功后只清掉这次授权状态，不替用户重跑被中断的操作——由用户自己
	// 再点一次刚才的操作。
	if err == nil && a.auth.loggedIn() {
		a.cancelAuthGate("")
	}
	// 登录 / 退出会改未读与角标偏好口径，托盘图标同步一次（去重后是空操作）。
	a.syncTrayBadgeFromApp()
}
