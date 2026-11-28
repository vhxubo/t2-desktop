package main

import (
	"log"

	"github.com/egoist/mygo"
)

// appDeps 是进程级的共享依赖：一个进程一份，所有窗口共用。
//
// 代理、外观、图片缓存与离线缓存都必须是全应用一份：各窗口建一份会让代理
// 切换只对一扇窗口生效，而离线缓存（cache/offline.json）被各自整份写回时
// 后写的会覆盖前写的阅读记录。
type appDeps struct {
	dir        string
	proxy      *proxyManager
	theme      *themeManager
	images     *imageCache
	kv         *localKV
	closeMode  *closeModeStore
	disclaimer *disclaimerStore
	// commentCostPrefs 是评论费用的两个开关，进程级一份（见 comment_cost_prefs.go）。
	commentCostPrefs *commentCostPrefsStore
	// watchLaterPrefs 是稍后再看的打开行为（默认移除 / 保留并区分已读），
	// 进程级一份（见 watch_later_prefs.go）。
	watchLaterPrefs *watchLaterPrefsStore
	// imagePrefs 是图片显示的两项偏好：默认不加载图片、动图自动播放，
	// 进程级一份（见 image_prefs.go）。
	imagePrefs *imagePrefsStore
	// typePrefs 是阅读排版的五项偏好（见 typography.go），进程级一份。
	typePrefs *typographyStore
	// updateMirror 是更新包下载加速入口的选择，进程级一份（见 update_mirror.go）。
	updateMirror *updateMirrorStore
	// updateChannel 是「稳定渠道」的选择，进程级一份（见 update_channel.go）。
	updateChannel *updateChannelStore
	// updateIdlePrefs 是「闲时自动下载更新」的开关，进程级一份（见
	// update_idle_prefs.go），默认开启。
	updateIdlePrefs *updateIdlePrefsStore
	// updateIntervalPrefs 是后台检查更新间隔，进程级一份，默认 6 小时。
	updateIntervalPrefs *updateIntervalPrefsStore
	// notificationPrefs 是通知偏好，进程级一份（见 notification_prefs.go）。
	notificationPrefs *notificationPrefsStore
	// autoSignPrefs 是「打开应用时自动签到」的开关，进程级一份（见
	// auto_sign_prefs.go），默认开启。
	autoSignPrefs *autoSignPrefsStore
	// sidebarPrefs 是首页到「节点」之前导航入口的显示与排序偏好，进程级一份
	// （见 sidebar_prefs.go）。
	sidebarPrefs *sidebarPrefsStore
	// commands 是命令快捷键 / 收藏 / 最近使用的偏好，进程级一份。
	commands *commandPrefs
	// zoomPrefs 是界面缩放偏好，进程级一份（见 zoom_prefs.go）。
	zoomPrefs *zoomPrefsStore
	// bossKeyPrefs 是老板键的启用状态与系统热键，进程级一份（见 boss_key_prefs.go）。
	bossKeyPrefs *bossKeyPrefs
	desktop      *desktop
}

// newAppDeps 造一份独立的共享依赖：无头测试时每个 app 自己
// 一份，互不干扰。
func newAppDeps(dir string) appDeps {
	if dir == "" {
		dir = configDir()
	}
	return appDeps{
		dir:                 dir,
		proxy:               newProxyManager(dir),
		theme:               newThemeManager(dir),
		images:              newImageCache(dir),
		kv:                  newOfflineKV(dir),
		closeMode:           newCloseModeStore(dir),
		disclaimer:          newDisclaimerStore(dir),
		commentCostPrefs:    newCommentCostPrefsStore(dir),
		notificationPrefs:   newNotificationPrefsStore(dir),
		watchLaterPrefs:     newWatchLaterPrefsStore(dir),
		imagePrefs:          newImagePrefsStore(dir),
		typePrefs:           newTypographyStore(dir),
		updateMirror:        newUpdateMirrorStore(dir),
		updateChannel:       newUpdateChannelStore(dir),
		updateIdlePrefs:     newUpdateIdlePrefsStore(dir),
		updateIntervalPrefs: newUpdateIntervalPrefsStore(dir),
		autoSignPrefs:       newAutoSignPrefsStore(dir),
		sidebarPrefs:        newSidebarPrefsStore(dir),
		commands:            newCommandPrefs(dir),
		zoomPrefs:           newZoomPrefsStore(dir),
		bossKeyPrefs:        newBossKeyPrefs(dir),
	}
}

// deps 是进程级那份共享依赖：所有窗口都从这里建，不各自造一份。
func (b *desktop) deps() appDeps {
	return appDeps{
		dir:                 b.dir,
		proxy:               b.proxy,
		theme:               b.theme,
		images:              b.images,
		kv:                  b.kv,
		closeMode:           b.closeMode,
		disclaimer:          b.disclaimer,
		commentCostPrefs:    b.commentCostPrefs,
		notificationPrefs:   b.notificationPrefs,
		watchLaterPrefs:     b.watchLaterPrefs,
		imagePrefs:          b.imagePrefs,
		typePrefs:           b.typePrefs,
		updateMirror:        b.updateMirror,
		updateChannel:       b.updateChannel,
		updateIdlePrefs:     b.updateIdlePrefs,
		updateIntervalPrefs: b.updateIntervalPrefs,
		autoSignPrefs:       b.autoSignPrefs,
		sidebarPrefs:        b.sidebarPrefs,
		commands:            b.commands,
		zoomPrefs:           b.zoomPrefs,
		bossKeyPrefs:        b.bossKeyPrefs,
		desktop:             b,
	}
}

// newApp 建一个独立的界面状态（无头测试用；没有进程级单例时自己建一份会话）。
func newApp(dir string) *app { return newAppWithDeps(newAppDeps(dir), nil) }

// newMainApp 建主窗口的界面状态：会话与共享依赖都来自进程级单例。
func newMainApp(d *desktop) *app {
	a := newAppWithDeps(d.deps(), d.auth)
	a.autoLoad = true
	// 冷启动时已有会话也要读一次名单：缓存已撑住首帧，这里拉最新一份。
	a.ensureContentFilter(false)
	return a
}

// schemeWarning 返回回调协议的注册结果。注册晚于 app 构建，所以有进程级
// 单例时必须实时查；无头测试没有单例，用 app 上注入的字段。
func (a *app) schemeWarning() string {
	if a == nil {
		return ""
	}
	if a.desktop != nil {
		return a.desktop.schemeWarning()
	}
	return a.schemeWarn
}

// updatesEnabled 报告更新插件是否已安装。这个标记在 mygo.Use 之后才由 main
// 立起来，晚于 newMainApp，所以窗口不能构造时快照一次就一直用：否则设置页
// 的「检查更新」会以为插件没装而直接返回，点了没反应。托盘同理，都实时查。
func (a *app) updatesEnabled() bool {
	return a != nil && a.desktop != nil && a.desktop.updates
}

func newAppWithDeps(d appDeps, auth *AuthManager) *app {
	if auth == nil {
		auth = newAuthManagerAt(d.dir, d.proxy)
	}
	a := &app{
		auth:                     auth,
		desktop:                  d.desktop,
		proxy:                    d.proxy,
		theme:                    d.theme,
		client:                   &Client{Auth: auth, Proxy: d.proxy},
		images:                   d.images,
		kv:                       d.kv,
		closeMode:                d.closeMode,
		disclaimer:               d.disclaimer,
		commentCostPrefs:         d.commentCostPrefs,
		notificationPrefs:        d.notificationPrefs,
		watchLaterPrefs:          d.watchLaterPrefs,
		imagePrefs:               d.imagePrefs,
		typePrefs:                d.typePrefs,
		updateMirror:             d.updateMirror,
		updateChannel:            d.updateChannel,
		updateIdlePrefs:          d.updateIdlePrefs,
		updateIntervalPrefs:      d.updateIntervalPrefs,
		autoSignPrefs:            d.autoSignPrefs,
		sidebarPrefs:             d.sidebarPrefs,
		commands:                 newCommandRegistry(d.commands),
		zoomPrefs:                d.zoomPrefs,
		bossKeyPrefs:             d.bossKeyPrefs,
		draftDir:                 d.dir,
		tabs:                     make([]*tabState, len(tabSpecs)),
		lastTab:                  -1,
		navSel:                   tabID(0),
		pageName:                 "list",
		coins:                    newCoinState(),
		pandora:                  newPandoraState(),
		profile:                  newProfileState(),
		commentCost:              newCommentCostState(),
		diagnosticsIncludeNetLog: true,
	}
	// HTTP 出口的全局授权拦截：任何 insufficient_scope 都会回到这里登记弹窗，
	// 不需要每个调用点自己接。必须在 a 建好之后再挂，回调要引用它。
	a.client.onAuthError = a.handleGlobalAuthError
	// 设置窗口的关键词 / 时段草稿从已保存偏好起手；无头测试直接渲染设置页时也一致。
	a.syncNotifyDrafts()
	// 草稿启动时就读进内存，侧边栏角标与草稿页首帧就是对的（文件不存在或
	// 损坏都按空草稿处理）。
	a.drafts = newDraftStore(d.dir)
	if d.desktop != nil {
		// 退出动作建单例时就有。回调协议注册、原生通知、托盘和更新插件都
		// 晚于 app 构建才就绪，窗口必须实时查 desktop（见 schemeWarning /
		// nativeNotifier / trayIsReady / updatesEnabled），不能在这里拍快照。
		a.quitApp = d.desktop.quitProgram
	}
	// 托盘的「退出」与窗口关闭走同一条退出流程；测试里换成记录调用，无头
	// 环境没有主循环，不能真的退出。先立 quitting：退出时主窗口的 OnClose
	// 不能再把这次退出拦成「收进托盘」。
	if a.quitApp == nil {
		a.quitApp = func() { a.quitting = true; mygo.App.Quit() }
	}
	// 本地缓存是"先读文件、后发请求"的首屏底稿：启动时就把金币与阅读记录
	// 装进内存，第一帧就能画出来。文件不存在或损坏都只是空缓存（共享的
	// kv 只会真正读一次盘）。
	if err := a.kv.load(); err != nil {
		log.Printf("离线缓存不可用：%v", err)
	}
	// 内容屏蔽名单也先摆缓存：有缓存时首帧就能按名单过滤，后台再拉最新一份。
	a.contentFilter = newContentFilterState()
	a.loadContentFilterCache()
	a.loadCoinCache()
	a.loadReadingHistory()
	a.loadPostReads()
	a.loadWatchLater()
	// 图库配置也要在首帧前就位：编辑器工具面板打开时不能还是空列表。
	a.loadImageHosts()
	for i := range a.tabs {
		a.tabs[i] = &tabState{}
	}
	a.loadNodePrefs()
	a.bindAuth()
	a.bindNetworkStatus()
	a.rebuildMarkdownViews()
	a.viewer = &imageViewer{}
	a.registerBuiltinCommands()
	return a
}
