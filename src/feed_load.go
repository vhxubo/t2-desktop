package main

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"
)

func (a *app) load(idx, page int) {
	a.loadFor(toastMain, idx, page)
}

// loadFor 是指定窗口的列表加载：通知窗口、资料窗口里的内容都复用这一套分页
// 与错误处理，缺权限时授权弹窗要回到发起请求的那个窗口。
func (a *app) loadFor(owner toastTarget, idx, page int) {
	if idx < 0 || idx >= len(a.tabs) {
		return
	}
	st := a.tabs[idx]
	spec := a.specFor(idx)
	a.loadSpec(owner, st, spec, page,
		func() { a.loadFor(owner, idx, page+1) })
}

// loadSpec 是通用的列表加载：把 spec 的第 page 页拉回来填进 st。「我的」
// 窗口里的四类内容也走这条路，所以它按 spec 而不是按侧边栏下标工作。owner
// 是发起这次加载的窗口；next 是整页都被屏蔽时自动续拉下一页的回调（没有则
// 为 nil）。授权成功后应用不自动重拉，由用户自己刷新或重新打开页面。
func (a *app) loadSpec(owner toastTarget, st *tabState, spec tabSpec, page int, next func()) {
	if st == nil || page < 1 {
		return
	}
	// 兼容直接给 items 塞数据的旧状态（无头测试、本地恢复）：续拉时把它当
	// 成原始行，去重与过滤都从它派生，不会把已有行丢掉。
	if page > 1 && len(st.raw) == 0 && len(st.items) > 0 {
		st.raw = append([]Item(nil), st.items...)
	}
	if st.loading {
		return
	}
	if page == 1 {
		a.preloadFeedCache(st, spec)
	}
	st.authWait = false
	if spec.NeedsAuth && !a.auth.loggedIn() {
		st.err = "需要登录后才能查看「" + spec.Label + "」"
		return
	}
	st.loading = true
	st.err = ""
	st.moreErr = ""
	st.page = page
	a.reqSeq++
	gen := a.reqSeq
	st.gen = gen
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	go func() {
		defer cancel()
		res, err := a.client.fetch(ctx, spec, page)
		a.publish(func() {
			if st.gen != gen { // a newer request superseded this one
				return
			}
			st.loading = false
			if err != nil {
				// 首页因授权失败时，弹窗负责去补权限；把这一页标成等待授权，
				// 避免每帧重建都再发一次注定失败的请求。
				if a.handleAuthErrorFor(owner, err) {
					st.authWait = true
				}
				if page == 1 {
					// 首屏失败但列表来自本地缓存且是网络问题：保留内容，
					// 页头说明这是缓存，而不是整页换成错误。
					if st.fromCache && feedOfflineError(err) {
						a.markFeedOffline(st)
					} else {
						st.err = friendlyError(err)
						st.raw = nil
						st.items = nil
						st.hidden = 0
						st.filterSkip = 0
						st.fold.reset()
						a.clearFeedCacheState(st)
					}
				} else {
					// 已有内容时续拉失败：保留当前列表，在列表底部提示。
					st.moreErr = friendlyError(err)
				}
				return
			}
			st.moreErr = ""
			// raw 留着全部原始行：屏蔽 / 取消后按它重算 items，不重新请求。
			// 去重也以 raw 为准，重复页不会因为「过滤后没新增」被误判到底。
			rawAdded := 0
			if page == 1 {
				st.raw = append([]Item(nil), res.Items...)
				st.fold.reset()
				st.list.ScrollTo(0, ui.Start)
				st.noMore = len(res.Items) == 0
				st.filterSkip = 0
				rawAdded = len(st.raw)
			} else {
				seen := make(map[string]bool, len(st.raw))
				for _, it := range st.raw {
					seen[it.Key] = true
				}
				for _, it := range res.Items {
					if !seen[it.Key] {
						st.raw = append(st.raw, it)
						seen[it.Key] = true
						rawAdded++
					}
				}
				// 服务端返回空页或没有新增条目：标记到底，避免无限加载。
				// 必须用原始响应判断：整页都被屏蔽时过滤后的新增是 0，
				// 按它判断会把后面的页永远挡在「到底」之外。
				st.noMore = rawAdded == 0
			}
			st.total = res.Total
			st.totalPages = res.TotalPages
			st.page = page
			st.loaded = true
			st.items, st.hidden = a.filterItems(spec, st.raw)
			// 分组按整份可见 items 重算：第 2 页正好接上第 1 页末尾的同一个人时，
			// 尾部那一组要跟着变长，不能因为分两次到达就断成两组。
			st.refold(spec)
			if page == 1 {
				// 首屏成功了：缓存标记清掉，并把这份首屏写回本地。
				a.clearFeedCacheState(st)
				a.saveCachedFeed(spec, st.raw, st.total, st.totalPages)
			}
			// 只预取本次新增且可见的条目：被屏蔽作者的头像不该被下载。
			if rawAdded > 0 {
				a.prefetchVisibleAvatars(st.items, res.Items)
			}
			// 整页都被过滤掉时自动续拉下一页，最多连续跳过 3 页，免得为了
			// 找一条内容把配额打光。续拉失败照旧走 moreErr，不影响已有列表。
			if spec.FilterBlocked && len(st.items) == 0 && rawAdded > 0 &&
				st.filterSkip < contentFilterSkipPages && next != nil &&
				(st.totalPages == 0 || page < st.totalPages) {
				st.filterSkip++
				next()
			}
		})
	}()
}

// ensureLoaded is a guarded job: it starts at most one request per tab
// until the tab has been loaded, and can be called from every rebuild.
func (a *app) ensureLoaded() {
	if !a.autoLoad {
		return
	}
	spec := a.specFor(a.tab)
	st := a.tabs[a.tab]
	// 名单未落定前先别露出会被屏蔽的帖子；最多等 5 秒，超时按无名单放行。
	// 等待期间也确保那次 GET 已经发出（后台登录流程可能还没走到）。
	if spec.FilterBlocked && !a.contentFilter.ready(a.auth.loggedIn()) {
		a.ensureContentFilter(false)
		return
	}
	if st.loading || st.loaded || st.authWait {
		return
	}
	// 侧边栏切换已经排了重新请求：防抖 / 节流到期前让路，别让每帧兜底
	// 抢先把这一页的请求发出去，否则连点多个页时防抖形同虚设。
	if a.sidebarRefresh.hasPending() {
		return
	}
	// 被限流后不要每帧重发：闸门在退避期内会拒绝所有 API 请求，这里连
	// 失败的本地回调也不必再排一遍，页面上的提示保留第一次的秒数。
	if a.client != nil && a.client.rateGate().remaining() > 0 {
		return
	}
	// 网络未连接时状态机会弹窗并暂停全应用重试，这里也别每帧发注定失败的
	// 请求（transport 仍会兜底拦下，但连失败的本地回调都不必排）。
	if st := a.proxy.netStatus(); st != nil && st.isOffline() {
		return
	}
	if spec.NeedsAuth && !a.auth.loggedIn() {
		return
	}
	a.load(a.tab, 1)
}

func (a *app) reloadCurrent() {
	st := a.tabs[a.tab]
	if st.loading {
		return
	}
	st.authWait = false
	st.loaded = false
	st.raw = nil
	st.items = nil
	st.hidden = 0
	st.filterSkip = 0
	st.fold.reset()
	st.err = ""
	st.moreErr = ""
	st.noMore = false
	a.clearFeedCacheState(st)
	st.list.ScrollTo(0, ui.Start)
	a.load(a.tab, 1)
}

// refreshTab 是用户主动刷新（点当前页、失败重试）：重新拉第一页，成功后
// 整份列表换成最新内容并回到顶部。切页走 refreshTabSilently，不会把已经
// 读到第 50 条的位置丢掉。
//
// 请求期间先留着旧内容，不先清空列表，不会闪一下空白。正在加载、正在等
// 授权时不动，免得两次请求抢同一份结果。
func (a *app) refreshTab(idx int) {
	if _, ok := a.beginTabRefresh(idx); !ok {
		return
	}
	a.load(idx, 1)
}

// beginTabRefresh 是两种刷新的公共前置：校验下标与在途状态，需要登录的页
// 不发注定失败的请求，并把对应分区角标标成已读（角标说明的是上次离开之后
// 新增了多少，看完这一页它就该消失，见 follows.go 与 section_unread.go）。
// 返回 false 表示这次刷新应当跳过。
func (a *app) beginTabRefresh(idx int) (*tabState, bool) {
	if idx < 0 || idx >= len(a.tabs) {
		return nil, false
	}
	st := a.tabs[idx]
	if st == nil || st.loading || st.refreshing || st.authWait {
		return nil, false
	}
	// 需要登录的页交给选中处理去弹授权，这里不发注定失败的请求。
	if spec := a.specFor(idx); spec.NeedsAuth && !a.auth.loggedIn() {
		return nil, false
	}
	a.markTabRead(idx)
	st.err = ""
	st.moreErr = ""
	return st, true
}

// refreshTabSilently 是切到某一页时的刷新：已经加载过的页在后台合并新的
// 第一页，不重置 page、不清掉第 2 页以后的内容，也不把滚动位置弹回顶部。
// 第一次进入（尚未加载）仍按首屏处理。
func (a *app) refreshTabSilently(idx int) {
	st, ok := a.beginTabRefresh(idx)
	if !ok {
		return
	}
	if !st.loaded {
		a.load(idx, 1)
		return
	}
	a.silentRefreshTab(toastMain, idx)
}

// silentRefreshTab 在后台重拉第 1 页，并把新头部合并进现有列表。它不清空
// items、不重置 page、也不调用 ScrollTo：切走再切回来时，用户读到的位置与
// 翻过的页都还在。合并只动第一页覆盖到的行，第 2 页以后的内容原样保留；
// ListState 按条目的 Key 对齐，滚动位置跟着原来那条内容走。
func (a *app) silentRefreshTab(owner toastTarget, idx int) {
	if a.client == nil {
		return
	}
	if idx < 0 || idx >= len(a.tabs) {
		return
	}
	st := a.tabs[idx]
	spec := a.specFor(idx)
	if st == nil || st.loading || st.refreshing || st.authWait {
		return
	}
	if spec.NeedsAuth && !a.auth.loggedIn() {
		return
	}
	// 被限流、断网时连静默请求也别发：界面上的列表保持上次内容。
	if a.client.rateGate().remaining() > 0 {
		return
	}
	if net := a.proxy.netStatus(); net != nil && net.isOffline() {
		return
	}
	st.refreshing = true
	a.reqSeq++
	gen := a.reqSeq
	st.refreshGen = gen
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	go func() {
		defer cancel()
		res, err := a.client.fetch(ctx, spec, 1)
		a.publish(func() {
			if st.refreshGen != gen {
				return
			}
			st.refreshing = false
			if err != nil {
				// 失败不打扰正在读列表的用户：旧列表继续显示。授权问题仍走
				// 全球授权链路，补上权限后重跑这次静默刷新。
				if a.handleAuthErrorFor(owner, err) {
					st.authWait = true
				}
				return
			}
			a.mergeFreshPage(st, spec, res)
		})
	}()
}

// mergeFreshPage 把静默刷新拿到的第 1 页并进现有列表。第 1 页以外的旧条目
// 保留：用户已经翻到第 3 页时不能只留下新的 50 条。第一页整体替换而不是
// 逐条插入，避免已删除 / 已改序的帖子留在头部。
func (a *app) mergeFreshPage(st *tabState, spec tabSpec, res pageResult) {
	if st == nil {
		return
	}
	// 兼容直接给 items 塞数据的旧状态（无头测试、本地恢复）：把它当成
	// 已加载的原始行，才能保住已有内容与滚动位置。
	if len(st.raw) == 0 && len(st.items) > 0 {
		st.raw = append([]Item(nil), st.items...)
	}
	if st.page <= 1 || len(st.raw) == 0 {
		// 还没翻过页：整份换成最新的第一页。滚动位置不重置，行数相同时
		// 用户停在原来那一行附近。
		st.raw = append([]Item(nil), res.Items...)
		st.page = 1
		st.noMore = len(res.Items) == 0
		st.filterSkip = 0
	} else {
		fresh := make(map[string]bool, len(res.Items))
		merged := make([]Item, 0, len(res.Items)+len(st.raw))
		for _, it := range res.Items {
			merged = append(merged, it)
			fresh[it.Key] = true
		}
		for _, it := range st.raw {
			if !fresh[it.Key] {
				merged = append(merged, it)
			}
		}
		st.raw = merged
	}
	st.total = res.Total
	st.totalPages = res.TotalPages
	st.loaded = true
	st.items, st.hidden = a.filterItems(spec, st.raw)
	st.refold(spec)

	// 只预取本次第一页里可见条目的头像，被屏蔽作者不必下载。
	a.prefetchVisibleAvatars(st.items, res.Items)
	// 静默刷新成功后同样把新首屏写回缓存，断网时看到的是最近一次成功的内容。
	a.clearFeedCacheState(st)
	a.saveCachedFeed(spec, res.Items, res.Total, res.TotalPages)
}

// prefetchVisibleAvatars 预取 fresh 里当前可见条目的头像。入参 items 是过滤
// 后的可见列表：被屏蔽作者的头像不该被下载，列表页与静默刷新共用这一份判断。
func (a *app) prefetchVisibleAvatars(items, fresh []Item) {
	if len(fresh) == 0 {
		return
	}
	visible := make(map[string]bool, len(items))
	for _, it := range items {
		visible[it.Key] = true
	}
	target := make([]Item, 0, len(fresh))
	for _, it := range fresh {
		if visible[it.Key] {
			target = append(target, it)
		}
	}
	a.prefetchItemAvatars(target)
}

// reclickTab 是侧边栏一行的点击：点的不是当前这一页就交给选中变化去切页，
// 点的正是当前这一页就再刷新一次——选中值没变时 Sidebar 不报 Changed，
// 所以这一下挂在这一行自己的点击上。
func (a *app) reclickTab(idx int) {
	if idx != a.tab {
		return
	}
	// 再点当前页也要重新请求对应接口，同样过防抖 + 节流队列。
	a.scheduleSidebarRefresh(func() { a.refreshTab(idx) })
}
