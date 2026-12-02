package main

import (
	"context"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// app holds only data and widget state. Never store ui.Element or *Context:
// background work publishes results through Window.Update.
type app struct {
	auth *AuthManager
	// desktop 是进程级单例（见 desktop.go）：共享依赖、系统事件与窗口调度
	// 都挂在它上面。无头测试可以不建它，这时登录与退出只用本窗口的会话。
	desktop  *desktop
	proxy    *proxyManager
	theme    *themeManager
	client   *Client
	win      *mygo.Window
	srv      ui.Services
	autoLoad bool
	// frameSvc 是现在正在渲染的那一帧所属窗口的重绘服务（见 windowView）。
	// 图片预取据此把「加载完成」只通知到真正显示它的窗口，而不是重建所有
	// 附属窗口。只在 UI 线程读写。
	frameSvc ui.Services

	// viewer 是多图预览窗口的状态（见 image_viewer.go）：正文与每条评论各自
	// 成组，点任意一张配图打开这一组，左右翻页、滚轮缩放、按住左键拖动平移、
	// 右键另存为。预览画在自己的窗口里，不内嵌到详情页；同一个账号的多个窗口
	// 共用这一份状态与这一扇预览窗口。viewerNoteTimer 让另存为的结果说明到点
	// 自己撤掉。
	// viewerDoc / viewerPics 是「上一次认过图的那份解析结果」的小缓存：Markdown
	// 视图逐块问一遍，同一份文档不必每块都重认（见 picturesForDoc）。
	// 都只在 UI 线程读写。
	viewer          *imageViewer
	viewerWin       *mygo.Window
	viewerNoteTimer *time.Timer
	viewerDoc       *parser.Document
	viewerPics      []articlePicture
	// saveImagePathHook 是「另存为」系统对话框的测试替身：headless 里没有原生
	// 对话框，测试把它换成直接返回一个路径。为 nil 时走 mygo.Dialog.Save。
	saveImagePathHook func(raw string) (string, error)
	// downloadAvatarPathHook 是头像一键下载的测试替身：headless 里不碰真实
	// 下载目录，测试直接给出目标文件全路径。为 nil 时写到系统下载目录。
	downloadAvatarPathHook func(name string) (string, error)

	// 设置窗口里的代理草稿。保存前只改这些字段，不影响正在使用的 transport；
	// 点「保存」才写入 proxy.json 并立即切换。保存结果见 toasts.go 的 toast。
	proxyMode    int
	proxyURL     string
	proxyUser    string
	proxyPass    string
	proxyNoProxy string
	// proxyCheck 是「测试连通性」的进行状态；结果走窗口内 toast，不留在页面里。
	proxyCheck proxyCheckStatus

	// settingsTab 是设置窗口当前显示的分类。原来五块内容全堆在一个滚动区，
	// 页面长到要滚很久；分栏后每页只画一块，切换分类不丢已填的草稿。
	settingsTab int
	// resetConfirmOpen 是「一键重置所有设置」二次确认气泡的开合。
	resetConfirmOpen bool
	// typographyConfirmOpen 是「恢复默认排版」二次确认气泡的开合。
	typographyConfirmOpen bool
	// commands 是这个窗口的命令注册表。定义随窗口注册（Run 闭包要绑到本
	// 窗口），绑定 / 收藏 / 最近使用的偏好来自进程级共享的 commands.json。
	commands *commandRegistry
	// shortcutRecordingID 非空表示设置页正在等用户按下组合键；
	// shortcutCapture / shortcutCaptureFocus 把焦点交给录制框，好收到原始按键；
	// shortcutConflict 是最近一次录制遇到的冲突说明。
	shortcutRecordingID  string
	shortcutCapture      ui.Handle
	shortcutCaptureFocus int
	shortcutConflict     string
	// bossKeyPrefs 是老板键的启用状态与系统热键，进程级一份（见 boss_key.go）。
	bossKeyPrefs *bossKeyPrefs
	// bossKeyRecording 表示设置页正在等用户按下老板键；bossKeyCapture /
	// bossKeyCaptureFocus 把焦点交给录制框；bossKeyConflict 是最近的冲突说明。
	bossKeyRecording    bool
	bossKeyCapture      ui.Handle
	bossKeyCaptureFocus int
	bossKeyConflict     string
	// bossKeyHidden 表示窗口正被老板键隐藏；bossKeyShown 记下藏起来之前可见
	// 的窗口，再按一次只恢复这些。都只在主线程读写。
	bossKeyHidden bool
	bossKeyShown  []*mygo.Window

	// settingsWin 是设置窗口：代理、检查更新与图片缓存都收在这一个窗口里，
	// 不再是标题栏上的两个按钮。入口在主页侧边栏底部，见 sidebarFooter
	// 与 showSettings；只在主线程读写。
	settingsWin *mygo.Window
	// aboutWin 是「关于」窗口：开发者、邮箱、项目地址与 2Libra 主页都列在
	// 这一个窗口里。入口见 sidebarFooter 与 showAbout；只在主线程读写。
	aboutWin *mygo.Window
	// 网络调试窗口（见 netlog_ui.go）：查看进程级记录的所有 HTTP 请求。
	// netLogUnwatch 是记录器回调的反注册函数，窗口开着才非 nil；
	// netLogSel / netLogKind / netLogFilter 是列表的选中与筛选状态；
	// netLogLastRedraw 配合 netLogRedrawMu 给「新请求到达就刷新窗口」节流。
	// 都只在主线程读写（netLogChanged 在网络协程里只碰节流用的互斥量）。
	netLogWin        *mygo.Window
	netLogSel        int
	netLogKind       int
	netLogFilter     string
	netLogUnwatch    func()
	netLogRedrawMu   sync.Mutex
	netLogLastRedraw time.Time
	// 响应体查看器（见 netlog_json.go）：切好的行按条目 ID 与正文长度缓存，
	// 搜索词、当前命中与列表滚动位置只在当前条目里有效，换条目即归零。
	netLogBodyCache     *netLogBodyView
	netLogBodyCacheID   int
	netLogBodyCacheLen  int
	netLogBodyQuery     string
	netLogBodyLastQuery string
	netLogBodySel       int
	netLogBodyList      ui.ListState
	// 网络状态弹窗（见 netstatus.go / netstatus_ui.go）：请求失败确认离线后，
	// 状态机通知本窗口把 offlineDialogOpen 置位，由 dialogs 画出来；点「重新
	// 连接」走 retryNetwork 后台探测。netStatusUnwatch 是反注册函数。只在
	// UI 线程读写（回调经 publish 回到 UI 线程）。
	offlineDialogOpen bool
	offlineRechecking bool
	netStatusUnwatch  func()
	// cacheStatus 是设置窗口「图片缓存」一块的显示状态；统计在后台跑，
	// 结果回到主线程。
	cacheStatus cacheStatus
	// 诊断包导出（见 diagnostics.go）：includeNetLog 默认开，导出期间
	// exporting 置位来禁用按钮。pathHook 与 onExported 是测试钩子：无头环境
	// 没有原生保存对话框，导出完成后用它把结果同步回测试。只在 UI 线程读写。
	diagnosticsExporting     bool
	diagnosticsIncludeNetLog bool
	diagnosticsIncludePrefs  bool
	diagnosticsPathHook      func() (string, error)
	onDiagnosticsExported    func(path string, err error)
	// onSettingsOpen / onUpdateCheck / onCoinsOpen / onPandoraOpen /
	// onProfileOpen / onSignIn 是测试钩子：无窗口时用来确认按钮确实接上了
	// 动作。生产为 nil。
	onSettingsOpen func()
	onUpdateCheck  func()
	// onIdleAutoDownload 是测试钩子：无窗口时确认「闲时自动下载更新」接到了
	// 更新插件。生产为 nil。
	onIdleAutoDownload func(on bool)
	// onUpdateInterval / onUpdateRestart / onUpdateCancel 是测试钩子：无窗口时
	// 确认间隔切换、标题栏「重启更新」与「取消下载」按钮接上了动作。生产为 nil。
	onUpdateInterval func(hours int)
	onUpdateRestart  func()
	onUpdateCancel   func()
	onCoinsOpen      func()
	onPandoraOpen    func()
	onProfileOpen    func()
	onSignIn         func()
	onAboutOpen      func()

	tab     int
	lastTab int
	navSel  string // 左侧导航栏选中项的 id（"t"+序号），与 tab 保持同步
	// navWidth / navExpanded 是 Lobe DraggableSideNav 的持久状态：可拖拽调宽、
	// 可折叠成图标轨。默认折叠，宽度 0 让组件用它的展开默认值。
	navWidth    float32
	navExpanded bool
	tabs        []*tabState
	reqSeq      uint64
	// sidebarRefresh 把侧边栏切换后的重新请求排进防抖 + 节流队列，避免连续
	// 点击把配额耗在一闪而过的页面上；详见 sidebar_refresh.go。
	sidebarRefresh sidebarRefreshScheduler
	// sidebarPrefs 是首页到「节点」之前导航入口的显示与排序偏好，进程级一份
	// （见 sidebar_prefs.go），只在 UI 线程读写。
	sidebarPrefs *sidebarPrefsStore

	pageName    string // list / detail / login / drafts / watchlater / scores
	status      string
	loginMsg    string
	callbackURL string
	// 登录：点「登录」直接打开浏览器，loginPending 表示正在等系统跳回；
	// 只有失败或用户主动粘贴回调时才进入 login 页。
	loginPending bool
	// images 是全应用共用的图片缓存（见 image_cache.go）：登录账号、帖子
	// 作者、评论作者与通知操作者的头像，正文与评论里的表情、社区图标，
	// 以及帖子配图都由它统一管理，同一个地址只下载一次。下载完成前
	// userTag 先画按昵称生成的图案。
	images *imageCache
	// kv 是离线缓存（见 offline_store.go）：金币页的余额与资产曲线、阅读
	// 记录，以及每篇帖子缓存的正文。只读写本机文件，不发请求。
	kv *localKV
	// reading 是本机的阅读历史（最近打开的帖子）。启动后从本机缓存懒加载
	// 一次，与登录态无关。
	reading       []readingRecord
	readingLoaded bool
	readingList   ui.ListState
	// later 是本机的稍后再看（见 watch_later.go）；watchLaterPrefs 决定打开
	// 后移除还是保留。laterTab 是页面里的
	// 分段（0 稍后再看 / 1 浏览历史），lastLaterTab 用来接住分段切换并复位
	// 两个列表的滚动位置，laterList 是列表状态。页面见 watch_later_ui.go，
	// 和首页、草稿箱一样内嵌在主窗口，都只在主线程读写。
	later           []watchLaterRecord
	laterLoaded     bool
	laterList       ui.ListState
	laterTab        int
	lastLaterTab    int
	watchLaterPrefs *watchLaterPrefsStore
	// readAt / commentReadAt 是本机读过的帖子与评论（id → 首次打开时间），
	// 列表据此把读过的行置灰（见 post_read.go）。两者和阅读记录一样懒加载，
	// 存在同一个 read:local 缓存里，只记本机，不向服务端同步。只在 UI 线程
	// 读写。
	readAt        map[string]time.Time
	commentReadAt map[string]time.Time
	readLoaded    bool
	// toasts 是等着显示的窗口内提示（见 toasts.go）：操作结果先排队，等到
	// 对应窗口下一次重建时再交给 Lobe 的 feedback.ShowToast。可能由后台 goroutine（经 publish）
	// 写入，也由渲染帧读取，所以用 toastMu 保护，避免竞态。
	toasts  []toastNote
	toastMu sync.Mutex
	// schemeWarn 是「系统没有把回调协议关联到本应用」的说明，仅在这种情况下
	// 非空：它决定了浏览器授权后能不能自动跳回，得让用户在登录页看见。
	// 生产里实时读 desktop；这个字段只给无头测试注入（见 schemeWarning）。
	schemeWarn string
	// authGate 是全局授权弹窗：任何缺少权限的调用都收敛到这里，授权成功后
	// 重跑被中断的调用。
	authGate     authGate
	lastAuthHost toastTarget
	// contentFilter 是当前账号的内容屏蔽名单与运行状态（见 content_filter.go）。
	// 只在当前会话里保留一份，不放进 appDeps：名单不能进程级共享。
	contentFilter *contentFilterState

	// coins 是金币页的聚合状态：余额、今日明细、流水、统计与排行各自独立
	// 加载，某个高级接口未开通时只降级那一块。账号菜单里的金币数也读这里的
	// balance，两处显示始终是同一个数字。
	coins *coinState
	// coinWin 是金币窗口：金币页从「我的」窗口里独立出来，成为一个独立的
	// mygo 窗口。入口收在标题栏「我的」的账号菜单气泡里（见 profile_ui.go）。
	// coinShown 表示窗口此刻是否在屏幕上，金币数据此高亮。都只在主线程读写。
	coinWin   *mygo.Window
	coinShown bool
	// coinTagSeq 与 coinTagLoading 让过期的余额请求结果被丢弃，coinTagPending
	// 记下刷新期间又收到的请求，等这次请求回来再补一次。金币余额只在展开账号
	// 菜单 popover 时请求。都只在主线程读写。
	coinTagSeq     uint64
	coinTagLoading bool
	coinTagPending bool

	// pandora 是潘多拉抽卡弹窗的状态：今日盲盒、两次抽奖结果与弹窗开合。
	// 入口收在标题栏「我的」的账号菜单气泡里（见 profile_ui.go），弹窗画在
	// 主窗口的 dialogs 里；只在主线程读写。
	pandora *pandoraState

	// commentCost 是评论框上方那条「发评金币与徽章」状态栏的数据：我的徽章
	// （含 attributes）、佩戴状态与正在切换的那一枚（见 comment_cost.go）。
	// 它属于当前会话，与具体帖子无关，所以挂在这里而不是 detailState 上。
	commentCost *commentCostState
	// commentCostPrefs 是评论费用相关的两个开关（见 comment_cost_prefs.go）：
	// 金币消耗与徽章切换状态栏、发送按钮上的消耗金币数。进程级共享，
	// 所有已开窗口的评论框据此决定要不要画状态栏与数字。只在 UI 线程读写。
	commentCostPrefs *commentCostPrefsStore
	// imagePrefs 是图片显示的两项偏好（见 image_prefs.go）：默认不加载图片时
	// 正文与评论里的配图先画占位、点一下才下载；动图自动播放决定 gif / apng
	// 在正文与预览里是动图还是首帧。进程级共享，只在本窗口的界面里读。
	imagePrefs *imagePrefsStore
	// typePrefs 是阅读排版的五项偏好（见 typography.go）：正文与正文标题的字号、
	// 评论字号、行距、列表页宽与列表密度。进程级共享，只在 UI 线程读写。
	typePrefs *typographyStore
	// updateMirror 是更新包下载加速入口的选择（见 update_mirror.go）：默认
	// 不选、走「网络代理」里配置的代理。进程级共享，只在本窗口的界面里读。
	updateMirror *updateMirrorStore
	// updateChannel 是「稳定渠道」的选择（见 update_channel.go）：默认关闭，
	// 接收全部版本；打开后只收正式版。进程级共享，设置窗口据此画开关。
	updateChannel *updateChannelStore
	// updateIdlePrefs 是「闲时自动下载更新」的开关（见 update_idle_prefs.go）：
	// 默认开启。进程级共享，接收测试版时强制开启。
	updateIdlePrefs *updateIdlePrefsStore
	// updateIntervalPrefs 是后台检查更新间隔，进程级共享，默认 6 小时。
	updateIntervalPrefs *updateIntervalPrefsStore
	// autoSignPrefs 是「打开应用时自动签到」的开关，进程级共享。
	autoSignPrefs *autoSignPrefsStore
	// autoSignStarted 保证本窗口只尝试一次自动签到；窗口关掉重开不会重复。
	// autoSignNotice 是签到成功后的顶部 Alert 提示，nil 表示没有要显示的提示。
	autoSignStarted bool
	autoSignNotice  *autoSignNotice
	// revealedImages 是「默认不加载图片」模式下已经点开过的配图地址：点过一次
	// 之后这张图不再退回占位。只在 UI 线程读写。
	revealedImages map[string]bool

	detail      *detailState
	detailStack []*detailState // 正文内联跳转的返回栈
	// detailWindows 是这扇主窗口开出的所有详情窗口（一篇一扇，可合并成
	// 一扇带标签的窗口）。详情窗口与主窗口互不牵连：关掉一篇不影响别的
	// 标签、别的窗口；主窗口关掉后详情窗口仍可继续看，最后一扇窗口关掉时
	// 这个账号的界面才真正收掉。都只在主线程读写。
	detailWindows []*detailWindow
	nextDetailID  int
	mainClosed    bool // 主窗口已经真的关掉，但还有别的窗口开着
	// finalized 保证这个账号的界面只收尾一次：所有窗口（主窗口、详情窗口与
	// 各附属窗口）都关掉时才 finalize，晚到的窗口关闭回调不再重复收尾。
	finalized    bool
	emojis       map[string]emojiInfo
	emojiLoading bool
	emojiTried   bool
	md           *markdown.Options
	// feedMd 是动态行正文的 Markdown 选项：和详情页正文共用同一套块渲染，
	// 只换成列表用的紧凑字号并让点击落到整行（shareSelection）。
	feedMd *markdown.Options
	// commentMd 是评论正文的 Markdown 选项：与正文同一套渲染，字号更小
	// （commentTextStyle），让评论区比正文紧凑一号。浅色主题另有一份
	// commentMdLight，把引用 / 代码 / 表格这些辅助块铺成 Lobe 派生的淡灰；
	// 列表行另有一对 shareSelection 版本，让正文点击落到整行。四份都在启动
	// 时建好，渲染时按窗口外观二选一，不复制 Options（它带 sync.Map）。
	commentMd          *markdown.Options
	commentMdLight     *markdown.Options
	commentMdList      *markdown.Options
	commentMdListLight *markdown.Options
	// bioMd 是资料卡「个人简介」的 Markdown 选项：介绍正文可能带标题、
	// 列表与表情，字号取 userCardBioFontSize。
	bioMd *markdown.Options
	// mdBreaks 缓存「软换行 → 硬换行」改写后的 Markdown 源文，键是原文。
	// 只在 UI 线程读写，见 hardBreakSource。
	mdBreaks map[string]string

	// 通知 / 消息中心：未读数、SSE 长连接与原生通知。
	unread        int
	unreadLoading bool
	unreadGen     uint64
	// sectionUnread 是未读数接口带回来的分区计数（首页 / 社区 / 关注 / 徽章 /
	// 追更内容），给侧边栏对应浏览页挂红点。与 unread 同一次请求拿到，
	// 只在主线程读写，见 section_unread.go。
	sectionUnread notificationUnreadCounts
	// notifWin 是通知窗口：通知独立成一个 mygo 窗口，不再是主窗口里的页面
	// 或弹窗。入口见 showNotifications；只在主线程读写。
	notifWin *mygo.Window
	// notifShown 表示通知窗口此刻是否在屏幕上，由窗口的 show / hide / closed
	// 事件维护：铃铛据此高亮，免得每帧去问一次原生窗口（那是跨线程调用）。
	// 只在主线程读写。
	notifShown bool
	// profileWin 是「我的」窗口：点标题栏上的登录头像打开，概览 / 内容 /
	// 回复 / 徽章 / 权限分五个标签页。入口见 showProfile，界面与数据在
	// profile.go、badges.go 与 profile_ui.go。只在主线程读写。
	profileWin *mygo.Window
	// profile 是「我的」窗口读的状态；profileShown 表示窗口此刻是否在屏幕上，
	// 头像按钮据此高亮。都只在主线程读写。
	profile      *profileState
	profileShown bool
	// profileMenuOpen 是标题栏「我的」账号气泡的开合：点账号标识弹出，里面
	// 收着金币、潘多拉与「我的」三个入口。只在主线程读写。
	profileMenuOpen bool
	// composeWin 是「发帖」窗口：入口是主页右下角的悬浮按钮（见 composeFab）。
	// compose 是它的草稿与各组件状态，界面与请求在 compose.go / compose_ui.go。
	// 都只在主线程读写；关窗口后草稿保留，退出登录时丢弃。
	composeWin *mygo.Window
	compose    *composeState
	// 本地草稿箱（见 draft.go / draft_ui.go）：drafts 是本机唯一的草稿集合，
	// draftDir 是配置目录（与 appDeps.dir 一致，固定存在 drafts/local.json）。
	// draftsList / draftsClearOpen 是草稿页的列表状态与清空确认弹窗；
	// draftPending / draftDirtySince / draftTimer 是 800ms 防抖 + 5s 上限的落盘节奏。
	// 都只在主线程读写；定时器回调经 publish 回来。
	drafts          *draftStore
	draftDir        string
	draftsList      ui.ListState // 发帖与动态那组
	draftsReplyList ui.ListState // 回复那组，与上一组分开，免得滚动状态串台
	draftsClearOpen bool
	draftPending    bool
	draftDirtySince time.Time
	draftTimer      *time.Timer
	// replyWin 是独立写评论窗口（见 reply_window.go）：入口是详情页评论框
	// 工具条上的展开图标。replyWinFor 是它正在编辑的那份 detailState——草稿
	// 一直存在那个状态里，所以关掉窗口或「收回评论区」都不会丢字。都只在
	// 主线程读写。
	replyWin    *mygo.Window
	replyWinFor *detailState
	// editWin 是「编辑」窗口（见 edit_window.go）：改已发表的帖子、改自己的
	// 评论、给帖子追加附言。edit 是这次编辑的原文与草稿，窗口关掉就丢弃——
	// 编辑是一次性的短操作，留一份旧正文只会在下次打开时盖掉最新内容。都只在
	// 主线程读写。
	editWin *mygo.Window
	edit    *editState
	// nodeEditWin 是「修改节点」窗口（见 node_edit_window.go），与编辑正文
	// 窗口完全独立：两个窗口各自计时、各自成功后关闭。nodeEdit 是这一次
	// 选择的节点与幂等键，窗口关掉就丢弃；只在 UI 线程读写。
	nodeEditWin *mygo.Window
	nodeEdit    *nodeEditState
	// hosts 是图库（图床）配置：几个内置预设加用户手工添加的项，落盘在
	// localKV 的 imagehosts:v1。hostActiveLabel 是当前激活项的名字，编辑器
	// 的工具面板直接把它绑到下拉框上。都只在 UI 线程读写，见 image_hosts.go。
	hosts           imageHostConfig
	hostActiveLabel string
	// proChecking 表示正在读当前账号的 Pro 状态 / 守护者角色（官方图床权限）。
	// 同一时刻只发一次请求，结果写回 auth 的令牌缓存；只在 UI 线程读写。
	proChecking bool
	// hostTesting 是正在测试的那条图库 ID：设置里点「测试这个图床」会上传
	// 一张 1×1 的测试图，结果用 toast 报告；只在 UI 线程读写。
	hostTesting string
	// 设置窗口「图库」一块的编辑草稿：hostEditLabel 是当前展开编辑的条目名字，
	// hostMaxDraft / hostMaxFor 把 int64 的 MaxBytes 接到 NumberInput 的
	// float64 上（切条目时重新读一次）。都只在 UI 线程读写。
	hostEditLabel string
	hostMaxDraft  float64
	hostMaxFor    string
	// uploads 是编辑器里所有图片上传任务（含已完成 / 失败的），按加入顺序
	// 串行执行。占位符 → 真实 URL 的替换、失败重试与移除都靠它；只在 UI
	// 线程读写，后台结果经 publish 回来，见 editor_upload.go。
	uploads      []*uploadJob
	uploadSeq    uint64
	uploadWorker bool
	// pendingPaste 是刚粘进来、还没插进正文的一组图片。输入框的 OnPaste
	// 回调不能直接改正文（输入框会把自己持有的文本写回去，覆盖掉外面写进去
	// 的内容），所以回调只登记来源并吞掉这次粘贴，等目标编辑器下一次构建、
	// 在构造输入框之前领走，见 editor_upload.go 的 drainPaste。只在 UI 线程
	// 读写。
	pendingPaste *pendingPaste
	// onUploadDone 是上传结束（成功或失败）的测试钩子：headless 没有主循环，
	// 靠它把结果同步回测试。生产为 nil。
	onUploadDone func(uploadJob)
	// pickImagePaths 是文件选择框的测试替身：headless 里没有原生对话框，
	// 测试把它换成直接返回几个路径。为 nil 时走 mygo.Dialog.Open。
	pickImagePaths func() ([]string, error)
	// nodes 是节点表的共享缓存（内存 + cache/offline.json，见 nodes.go）：
	// 发帖级联选择用它，节点页以后也读这一份。只在主线程读写。
	nodes nodeCache
	// nodeCat 是首页筛选、配置弹窗与发帖窗口共用的节点目录（见
	// node_catalog.go）：单飞加载、共享缓存，避免多处并发拉同一份节点表。
	nodeCat nodeCatalog
	// nodeShortcuts / nodeEditor 是首页节点筛选的侧边栏快捷入口（见
	// node_shortcuts.go）：每个入口自带排序偏好，随快捷入口一起落盘；
	// editor 是配置弹窗的草稿，只在主线程读写。
	nodeShortcuts []nodeRef
	nodeEditor    nodeEditor
	nodeRailOpen  bool
	// userCardWin 是「用户资料」窗口：点任何一处统一用户标识（头像 + 昵称）
	// 打开，见 user_ui.go 的 userTag；userCard 是它读的状态，userCardShown
	// 表示窗口此刻是否在屏幕上。界面与请求在 user_card.go / user_card_ui.go。
	// 都只在主线程读写。
	userCardWin   *mygo.Window
	userCard      *userCardState
	userCardShown bool
	// followsWin 是「关注与粉丝」窗口（见 follows.go / follows_ui.go）：入口是
	// 「我的」窗口概览里的粉丝 / 关注两个统计块。follows 是它读的状态，
	// followsShown 表示窗口此刻是否在屏幕上。都只在主线程读写。
	followsWin   *mygo.Window
	follows      *followsState
	followsShown bool
	// followUnread 是关注流未读数，作为侧边栏「动态」一项的角标；
	// followUnreadGen 丢弃过期的未读数请求。都只在主线程读写。
	followUnread    int
	followUnreadGen uint64
	// searchWin 是搜索窗口：入口是标题栏搜索框的命令面板。search 是它的输入、
	// 结果与防抖状态，界面与请求在 search.go / search_ui.go。都只在主线程读写。
	// 标题栏输入框与它共用 search.q：点输入框默认是命令面板（见 command_palette.go），
	// 切到「搜索」模式才把 q 带进搜索窗口。
	searchWin *mygo.Window
	search    *searchState
	// palette 是标题栏搜索框的命令面板状态（开合与高亮项）。
	palette paletteState
	// trayReady 只在无头测试里手动模拟托盘可用性。生产里托盘是进程级资源，
	// 由 desktop 在应用就绪后才创建（晚于 app 构建），窗口必须实时查 desktop
	// 的托盘状态，不能用构建时的快照（见 window_mode.go 的 trayIsReady）。
	trayReady bool
	// closeMode 是「关闭主窗口时」的偏好（见 window_mode.go），落盘在
	// window.json。只在主线程读写。
	closeMode *closeModeStore
	// disclaimer 是首次启动声明的进程级状态（见 disclaimer.go）：全应用一份，
	// 只弹一次；claim 成功后把 disclaimerOpen 置位，由 dialogs 画出来。
	disclaimer     *disclaimerStore
	disclaimerOpen bool
	// aboutDisclaimerOpen 是「关于」窗口里重看声明弹窗的开合（见
	// disclaimer_ui.go）。与 disclaimerOpen 分开：重看只读、不写 seen，
	// 也不会让主窗口跟着画一遍。只在主线程读写。
	aboutDisclaimerOpen bool
	// closePromptOpen / closeRemember 是关闭提示弹窗的状态：是否正在询问
	// 「收进托盘 / 退出应用」，以及这次要不要记住选择。只在主线程读写。
	closePromptOpen bool
	closeRemember   bool
	// quitting 表示已经在退出流程里：这时主窗口的 OnClose 不能再把退出拦成
	// 「收进托盘」。由 OnBeforeQuit 与托盘的「退出」置位。
	quitting bool
	// quitApp 退出应用，生产里是 mygo.App.Quit；无头测试换成记录调用，
	// 没有主循环时不能真的走退出流程。
	quitApp       func()
	streamLive    bool
	watchCancel   context.CancelFunc
	watchGen      uint64
	notifSeen     map[string]bool
	notifBaseline bool
	notifPollGen  uint64
	notifTimer    *time.Timer
	// notifPollTimer 是关掉实时长连接后的兜底轮询：定时刷新未读数、列表与
	// 桌面通知。开着 SSE 时始终为 nil，两者不会同时跑。
	notifPollTimer    *time.Timer
	notificationPrefs *notificationPrefsStore // 通知偏好，进程级共享并落盘
	// notifyKeywordDraft 是设置窗口「提醒关键词」输入框的草稿，点保存才落盘。
	notifyKeywordDraft string
	// notifyQuietFromDraft / notifyQuietToDraft 是免打扰时段输入框的草稿。
	notifyQuietFromDraft string
	notifyQuietToDraft   string
	// noticeTargets 是「原生通知 id → 目标地址」的映射：系统通知的点击回调
	// 只带 id，靠它把点击落回对应的帖子 / 评论，映射丢了就回到消息中心。
	noticeTargets map[string]string
	// notifInteractCache 是通知里快捷表态 / 打赏按需读取的帖子信息。通知
	// payload 不带节点 uuid 与自己的表态状态，只能现读详情；缓存下来避免
	// 同一篇帖子每次点开都多打一次详情（带令牌读详情还会给帖子加浏览量）。
	notifInteractCache map[string]notifInteractCached
	// notifActions 是通知里我自己发过的回复 / 表态 / 打赏的本地记账，落盘在
	// cache/notify.json（见 notification_actions.go）。网络回包成功后才写，
	// 通知行据此在正文下面补出自己的回复。
	notifActions notificationActionStore
	// seenNotifications 是一帧里「看到了就标已读」的消息：详情页在评论列表里
	// 发现目标评论进入了可视区时记下来，该帧构建结束再发请求（见
	// markNotificationSeen / flushSeenNotifications）。
	seenNotifications []string

	// onReplyPosted is a hook invoked after a reply is posted (or fails),
	// carrying the created reply and any error. It runs wherever publish
	// runs (the UI thread in the app, the network goroutine under headless
	// tests). Nil in production; used by tests to await completion.
	onReplyPosted func(created replyItem, err error)
	// onNotificationsRead 是「按条已读」落账后的测试钩子：headless 测试没有
	// 窗口，publish 在请求协程里直接执行，靠它把结果同步回测试。
	onNotificationsRead func(ids []string)
	// onAuthPrompt 是全局授权弹窗的测试钩子：弹窗打开时触发。生产为 nil。
	onAuthPrompt func()
	// onPostPublished 是发帖完成（成功或失败）后的测试钩子：headless 测试
	// 没有窗口，publish 在请求协程里直接执行，靠它把结果同步回测试。
	onPostPublished func(created createdTopic, err error)
	// onSearchDone 是搜索完成（成功或失败）后的测试钩子，原因同上。
	onSearchDone func(query string, err error)
	// onInteractDone 是收藏 / 表态完成（成功或失败）后的测试钩子，原因同上。
	onInteractDone func(err error)
	// onNodesLoaded 是节点表刷新完成（成功或失败）后的测试钩子，原因同上。
	onNodesLoaded func(err error)

	// scores 是评分榜页面的状态（见 scores_ui.go），和首页、草稿箱一样
	// 内嵌在主窗口，不单独占一扇窗口。只在主线程读写。
	scores *scoresState
	// zoomPrefs 是整页缩放偏好，进程级一份（见 zoom_prefs.go）。所有窗口
	// 的 view 每帧从它取缩放，设置页与命令面板改的也是这一份。
	zoomPrefs *zoomPrefsStore
}
