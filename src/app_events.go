package main

import "github.com/egoist/mygo"

// bindAuth 把会话变化接回本窗口。窗口开着时由窗口处理：它要重画、要弹授权；
// 进程级单例只从 onAuthChanged 里同步昵称与头像（见 noteAuthChange）。
func (a *app) bindAuth() {
	if a.auth == nil {
		return
	}
	// 回调记下它属于哪一次会话：重新授权换掉 a.auth 之后，旧会话迟到的
	// 刷新失败 / 401 不能把新会话的窗口切回登录页（那看起来就是刚授权完又
	// 掉登录）。
	auth := a.auth
	auth.setOnChange(func(err error) {
		a.publish(func() {
			if a.auth != auth {
				return
			}
			a.onAuthChanged(err)
		})
	})
}

// bindNetworkStatus 把进程级的网络状态机接回本窗口：离线/上线翻转时置位弹窗
// 状态并解冻界面。回调来自网络协程，统一经 publish 挪回 UI 线程。
func (a *app) bindNetworkStatus() {
	st := a.proxy.netStatus()
	if st == nil {
		return
	}
	a.netStatusUnwatch = st.addListener(func(offline bool) {
		a.publish(func() {
			if offline {
				a.offlineDialogOpen = true
			} else {
				a.offlineDialogOpen = false
				a.toast(toastMain, "网络已恢复")
			}
			a.redrawNetLogWindow()
		})
	})
}

// replaceAuth 换掉本窗口的会话（同一账号重新授权后令牌换了）：客户端、长
// 连接与界面全部改读新会话，然后按「刚登录」重建一次。
func (a *app) replaceAuth(auth *AuthManager) {
	if auth == nil || auth == a.auth {
		return
	}
	old := a.auth
	if old != nil {
		// 旧会话上可能还挂着在途请求：断开回调，迟到的失败不许再影响界面。
		old.detach()
	}
	a.auth = auth
	a.proChecking = false
	if a.client != nil {
		a.client.Auth = auth
	}
	a.bindAuth()
	a.onAuthChanged(nil)
}

// publish marshals a state change onto the UI thread, then rebuilds every
// window that shows the same state. In headless tests there is no window, so
// the change applies directly on the calling goroutine: anything it writes
// that a frame may read concurrently (maps especially) needs its own lock.
func (a *app) publish(fn func()) {
	if a.win == nil {
		fn()
		a.syncTrayBadgeFromApp()
		return
	}
	a.win.Update(func() {
		fn()
		// 未读数等状态在 fn 里改动，托盘角标跟着更新（去重后多数帧是空操作）。
		a.syncTrayBadgeFromApp()
		// 主窗口、通知窗口、设置窗口、「我的」窗口、金币窗口与发帖窗口读的是
		// 同一份状态：改完之后另外几个窗口也要重建，否则它们显示的仍是上一帧
		// 的未读数、代理状态、缓存大小或账号资料。
		a.redrawNotificationWindow()
		a.redrawSettingsWindow()
		a.redrawProfileWindow()
		a.redrawCoinWindow()
		a.redrawComposeWindow()
		a.redrawReplyWindow()
		a.redrawEditWindow()
		a.redrawNodeEditWindow()
		a.redrawUserCardWindow()
		a.redrawSearchWindow()
		a.redrawFollowsWindow()
		a.redrawViewerWindow()
		for _, h := range a.detailWindows {
			h.invalidate()
		}
	})
}

// rebuildMarkdownViews 按当前排版偏好重建五套 Markdown 选项。Options 带
// sync.Map，不能复制也不能原地改：这里只整体替换指针。只在 UI 线程调用。
func (a *app) rebuildMarkdownViews() {
	post, comment, bio := a.mdStyles()
	a.md = newMarkdownOptions(a, post, false, false)
	a.feedMd = newMarkdownOptions(a, feedTextStyle, false, true)
	a.commentMd = a.newCommentMarkdownOptions(comment, false, false)
	a.commentMdLight = a.newCommentMarkdownOptions(comment, true, false)
	a.commentMdList = a.newCommentMarkdownOptions(comment, false, true)
	a.commentMdListLight = a.newCommentMarkdownOptions(comment, true, true)
	a.bioMd = newMarkdownOptions(a, bio, false, false)
}

// invalidateReadingWindows 让本窗口所有会显示阅读内容或分段选项的窗口
// 下一帧重画。不改状态、不重建页面；只在 UI 线程调用。
func (a *app) invalidateReadingWindows() {
	if a == nil {
		return
	}
	if a.win != nil {
		a.win.Invalidate()
	}
	for _, h := range a.detailWindows {
		h.invalidate()
	}
	for _, win := range []*mygo.Window{
		a.notifWin, a.settingsWin, a.profileWin, a.userCardWin, a.searchWin, a.followsWin,
	} {
		if win != nil {
			win.Invalidate()
		}
	}
}

// applyTypographyChange 把新排版推给当前窗口：Markdown 选项绑在 app 上，
// 必须整体重建，然后重画所有读到它的窗口。只在 UI 线程调用。
func (a *app) applyTypographyChange() {
	a.rebuildMarkdownViews()
	a.invalidateReadingWindows()
}

// redrawNotificationWindow asks the notification window, when it is open, for
// a frame. Main thread only.
func (a *app) redrawNotificationWindow() {
	if win := a.notifWin; win != nil {
		win.Invalidate()
	}
}
