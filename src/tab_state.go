package main

import (
	"strconv"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
)

type tabState struct {
	list ui.ListState
	// raw 是接口返回并已按 Key 去重的全部条目，屏蔽与否都留着：在资料卡上
	// 屏蔽 / 取消屏蔽后要立刻重算 items，不能重新发请求。
	raw []Item
	// items 是 raw 按当前名单过滤后的可见列表；foldRows、渲染与头像预取
	// 只读它。未开过滤的 tab 里 items 就是 raw。
	items []Item
	// hidden 是 raw 里被剔除的条数，只用于页头说明。
	hidden int
	// filterSkip 是连续「整页被过滤」的页数，用来限制自动续拉。
	filterSkip int
	page       int
	total      int
	totalPages int
	loaded     bool
	loading    bool
	// cacheNote 是列表首屏来自本地缓存时的页头说明；cachedAt 是那份缓存的
	// 写入时间，fromCache 表示当前列表还没有被网络结果覆盖。
	cacheNote string
	cachedAt  time.Time
	fromCache bool
	// refreshing 表示后台静默刷新第一页正在进行；refreshGen 是它的回包
	// 代次，只认最新一次。它与分页加载用的 gen 分开，静默刷新不会顶掉
	// 正在续拉的下一页。
	refreshing bool
	refreshGen uint64
	noMore     bool // 分页已到底（空页 / 无新增），用于无限滚动停止
	err        string
	// moreErr 是「续拉下一页」失败的原因：首屏已经有内容时，续拉失败不能
	// 把整页换成错误页，只在新内容该出现的位置提示并可重试。
	moreErr string
	// authWait 表示首屏失败是在等全局授权把缺失的权限补上。等待期间
	// ensureLoaded 不再重发同一个注定 403 的请求；重新登录或用户点「重试」
	// 会清掉它。
	authWait bool
	gen      uint64

	// fold 是「最新评论」页的连续同用户聚合：相邻同名评论收成一组，超过两条
	// 才默认只露第一条（见 comments.go 的 groupComments）。它是 items 的派生
	// 数据，items 每次变动后由 refold 重算，不单独维护顺序。
	fold tabFold

	// 通知（弹窗）专用：分类筛选、关键词搜索、正在提交已读的 id 与勾选批量。
	// keyword 是已经生效的搜索词（拼进请求），keywordDraft 是输入框里的草稿：
	// 只有点「搜索」才应用，避免「输入即搜索」把配额耗在打字的中间状态上。
	filter       int
	keyword      string
	keywordDraft string
	reading      map[string]bool
	selected     map[string]bool
	// notifMu 保护上面两张表：真实窗口里它们只在 UI 线程读写，但无头测试
	// 没有窗口，publish 的落地回调就在后台 goroutine 里执行（标已读的收尾
	// 会在那里删这两张表）。不加锁会撞上并发 map 读写，直接把进程打崩。
	notifMu    sync.Mutex
	markingAll bool
	// 快捷回复：同一时刻只展开一条消息的输入框，草稿只属于那一条（换一条
	// 就清空）。posting 表示有一次回复在途，期间不再接受新的提交。都只在
	// UI 线程读写，网络结果经 publish 回来。
	quickReplyOpen    string
	quickReplyDraft   string
	quickReplyPosting bool
	quickReplyFocus   bool
	quickReplyField   ui.Handle

	// 行内快捷表态 / 打赏：同一时刻只展开一条消息的一个气泡，数据按需从
	// 帖子详情读取（通知 payload 不带节点 uuid），读到的目标与草稿都在这份
	// 状态里。网络结果经 publish 回到 UI 线程，不在这里保存任何 ui.Element。
	notifInteract notificationInteractState

	// 首页节点筛选：只在 UI 线程读写。filterOpen 是筛选 chip 的浮层，
	// filterSearch 是浮层顶部的搜索词，filterRoot 是左列展开的父 slug。
	// homeFilterNode 是首页的节点筛选；通知页的 filter 是另一种筛选，
	// 两者都是 int/struct 不同语义，不能共用一个字段。
	homeFilterNode nodeFilter
	filterOpen     bool
	filterSearch   string
	filterRoot     string
}

// tabFold 存一页的分组结果与展开状态。
type tabFold struct {
	on bool // 这个 tab 开着聚合；只有它为真时才读 groups
	// groups 覆盖 items 的全部行并保持原顺序；start 是组首条在 items 里的下标。
	groups []commentGroup
	// open 记哪几组被展开了。键是组首条评论的评论 ID，不放下标：列表会定时
	// 刷新，新评论插到最前面时下标整体后移，用下标会把展开状态挪到别组头上。
	open map[string]bool
	// rows 是 foldRows 的缓存。列表视图每帧都会要一遍可见行，而 items 与
	// 展开状态只在数据到达 / 用户点开收起时才变；不缓存的话每帧都要把整份
	// 列表重新展开、重新分配一遍。items 的签名（长度 + 首尾 Key）兜住绕过
	// refold 直接改 items 的地方（例如测试与恢复路径）。
	rows      []foldRow
	rowsValid bool
	rowsLen   int
	rowsHead  string
	rowsTail  string
}

// invalidateRows 让 foldRows 的缓存在下一次渲染时重建。
func (f *tabFold) invalidateRows() {
	f.rows = nil
	f.rowsValid = false
}

// tabID 把 tab 序号映射成导航项 id；导航轨的选中态由 selectTab 直接维护。
func tabID(i int) string { return "t" + strconv.Itoa(i) }

// refold 按当前 items 重算聚合分组。只对开着 FoldByAuthor 的端点做，其余
// tab 留一组「每行自成一组」的空结果。
func (st *tabState) refold(spec tabSpec) {
	st.fold.on = spec.FoldByAuthor
	st.fold.invalidateRows()
	if !spec.FoldByAuthor {
		st.fold.groups = nil
		st.fold.open = nil
		return
	}
	st.fold.groups = groupComments(st.items)
}

// reset 在整页重载（回到第 1 页）时清掉展开状态：刷新后还留着一堆展开的旧组，
// 会把刚刷新的一屏又撑长；分页追加不动它，用户展开过的那几组保持原样。
func (f *tabFold) reset() {
	f.groups = nil
	f.open = nil
	f.invalidateRows()
}

// open 报告某一组当前是否展开。组键取组首条的评论 ID，没有 ID 时退回它在
// items 里的下标——这种行不会与别的组撞键。
func (f *tabFold) openFor(g commentGroup) bool {
	if len(f.open) == 0 {
		return false
	}
	return f.open[foldKey(g)]
}

// toggle 折叠 / 展开一组并返回它现在是否展开。
func (st *tabState) toggle(g commentGroup) bool {
	if st.fold.open == nil {
		st.fold.open = make(map[string]bool)
	}
	key := foldKey(g)
	next := !st.fold.open[key]
	if next {
		st.fold.open[key] = true
	} else {
		delete(st.fold.open, key)
	}
	// 展开 / 收起改变可见行数，下一帧必须重新展开。
	st.fold.invalidateRows()
	return next
}

func foldKey(g commentGroup) string {
	head := g.members[0]
	if id := head.CommentID; id != "" {
		return id
	}
	return "at:" + strconv.Itoa(g.start)
}

// foldMinSize 是开始折叠的组大小：两条以内直接全部列出，超过两条才收成
// 「首条评论 + 展开入口」，免得两条的小聚合还要多点一次。
const foldMinSize = 3

// foldRow 是折叠后在列表里出现的一行。group 非 nil 时这一行是组首条评论：
// 它下面接着挂展开 / 收起入口（见 rows.go 的 foldRowView），total / open
// 只对这样的行有意义。折叠时组里其余成员不出现，展开后各自成行跟在后面。
type foldRow struct {
	item  Item
	group *commentGroup
	total int
	open  bool
}

// foldRows 展开成列表真正要画的可见行。超过两条的组先出首条评论，展开 /
// 收起入口挂在它下面（不是另起一行卡片）；折叠时组里只露这一条，展开时逐条
// 跟全部成员。两条以内的组、单条的组与没开聚合的 tab 都逐行列出。
func (st *tabState) foldRows() []foldRow {
	if st.fold.rowsValid && st.fold.rowsLen == len(st.items) && st.fold.rowsHead == itemsHeadKey(st.items) &&
		st.fold.rowsTail == itemsTailKey(st.items) {
		return st.fold.rows
	}
	rows := st.buildFoldRows()
	st.fold.rows = rows
	st.fold.rowsValid = true
	st.fold.rowsLen = len(st.items)
	st.fold.rowsHead = itemsHeadKey(st.items)
	st.fold.rowsTail = itemsTailKey(st.items)
	return rows
}

// itemsHeadKey / itemsTailKey 是 items 缓存签名用的首尾 Key。
func itemsHeadKey(items []Item) string {
	if len(items) == 0 {
		return ""
	}
	return items[0].Key
}

func itemsTailKey(items []Item) string {
	if len(items) == 0 {
		return ""
	}
	return items[len(items)-1].Key
}

// buildFoldRows 从 items 与分组状态重新展开可见行。只有 foldRows 在缓存
// 失效时调用。
func (st *tabState) buildFoldRows() []foldRow {
	if !st.fold.on || len(st.fold.groups) == 0 {
		rows := make([]foldRow, len(st.items))
		for i, it := range st.items {
			rows[i] = foldRow{item: it}
		}
		return rows
	}
	rows := make([]foldRow, 0, len(st.items))
	for gi := range st.fold.groups {
		g := &st.fold.groups[gi]
		if len(g.members) < foldMinSize {
			for _, it := range g.members {
				rows = append(rows, foldRow{item: it})
			}
			continue
		}
		open := st.fold.openFor(*g)
		rows = append(rows, foldRow{item: g.members[0], group: g, total: len(g.members), open: open})
		if !open {
			continue
		}
		for _, it := range g.members[1:] {
			rows = append(rows, foldRow{item: it})
		}
	}
	return rows
}
