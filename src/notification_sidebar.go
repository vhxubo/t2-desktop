package main

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/choice"
	"github.com/lobehub/lobe-mygo/pkg/display"
	"github.com/lobehub/lobe-mygo/pkg/lucide"
	lobetheme "github.com/lobehub/lobe-mygo/pkg/theme"
)

// 通知窗口的左侧分类栏。分类就是接口的 type / unread_only 参数（见
// notifications.go 的 notificationFilters），行由 Lobe 的 display.List 画：
// 选中态、悬停底色、图标与右端计数都交给组件，不另写一套导航样式。
// 只有底部两个常驻开关（原生通知、提示音）落在列表之外——它们是偏好，不是
// 分类，不该混进「点了会换列表」的那一列里。
//
// 计数只写拿得到的：当前分类用接口返回的 total，「未读」用未读数。接口没有
// 按分类拆的未读细分，所以不编造其它分类的数字，行尾留空。

// notifFilterKeyPrefix 是分类行的键前缀，点击后从键里取回分类序号。
const notifFilterKeyPrefix = "notif-filter-"

func notificationFilterIcon(i int) *ui.SVG {
	switch i {
	case notificationFilterUnread:
		return lucide.MailOpen()
	case notificationFilterReply:
		return lucide.MessageSquare()
	case notificationFilterMention:
		return lucide.AtSign()
	case notificationFilterReaction:
		return lucide.Smile()
	case notificationFilterReward:
		return lucide.Gift()
	case notificationFilterSystem:
		return lucide.Settings()
	}
	return lucide.Inbox()
}

// notificationFilterItems 是分类栏的数据：文案取 notificationFilters，计数按
// 上面那条规则给，键是固定前缀加序号。
func (a *app) notificationFilterItems(st *tabState) []display.ListItem {
	items := make([]display.ListItem, 0, len(notificationFilters))
	for i, f := range notificationFilters {
		items = append(items, display.ListItem{
			Key:   notifFilterKeyPrefix + strconv.Itoa(i),
			Label: f.Label,
			Icon:  notificationFilterIcon(i),
			Extra: a.notificationFilterCount(st, i),
		})
	}
	return items
}

// notificationFilterCount 给出行尾的计数：未读一直有数；其它分类只在它就是
// 当前分类（也就是接口刚返回了这一类的 total）时才写，免得把「一页里的条数」
// 冒充成「这一类共有多少条」。
func (a *app) notificationFilterCount(st *tabState, i int) string {
	if i == notificationFilterUnread {
		if a.unread > 0 {
			return strconv.Itoa(a.unread)
		}
		return ""
	}
	if i != st.filter || st.total <= 0 {
		return ""
	}
	return strconv.Itoa(st.total)
}

// notificationSidebar 画整列：分类列表占满剩余高度，两个开关贴在底部。
func (a *app) notificationSidebar(c *ui.Context, st *tabState) {
	tk := lobetheme.TokensOf(c)
	ui.Column(c).Width(notifSidebarWidth).Shrink(0).AlignSelf(ui.Stretch).
		Background(tk.BgLayout).BorderWidth(0, 1, 0, 0).BorderColor(tk.BorderSecondary).
		Padding(8, 8).Children(func() {
		ui.Column(c).Grow(1).MinHeight(0).Children(func() {
			a.notificationFilterList(c, st)
		})
		a.notificationSidebarPrefs(c)
	})
}

// notificationFilterList 是分类列表本体。点当前分类不重拉；点「未读」再点一次
// 回到「全部」，和以前未读数那个快捷切换是同一个手势。
func (a *app) notificationFilterList(c *ui.Context, st *tabState) {
	clicked := display.List(c, display.ListProps{
		Items:   a.notificationFilterItems(st),
		Active:  notifFilterKeyPrefix + strconv.Itoa(st.filter),
		Compact: true,
	})
	if clicked == "" {
		return
	}
	i, err := strconv.Atoi(strings.TrimPrefix(clicked, notifFilterKeyPrefix))
	if err != nil || i < 0 || i >= len(notificationFilters) {
		return
	}
	if i == st.filter {
		if i == notificationFilterUnread {
			a.setNotificationFilter(notificationFilterAll)
		}
		return
	}
	a.setNotificationFilter(i)
}

// notificationSidebarPrefs 是底部的两个常驻开关：原生通知与提示音。开关用
// Lobe 的 Switch，文案压到小字号——它们是偏好，权重低于上面的分类。
func (a *app) notificationSidebarPrefs(c *ui.Context) {
	ui.Column(c).FillWidth().Shrink(0).Gap(6).Padding(8, 8, 0, 8).Children(func() {
		a.notificationNativeToggle(c)
		a.notificationSoundToggle(c)
	})
}

// notificationSoundToggle 是「提示音」开关：关掉后桌面通知静音，通知列表与
// 未读数照旧。状态落在 notify.json 的 silent 上。
func (a *app) notificationSoundToggle(c *ui.Context) {
	tk := lobetheme.TokensOf(c)
	on := a.notifPrefs().soundEnabled()
	ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
		display.Text(c, "提示音", display.TextProps{
			Type: display.TextSecondary, FontSize: tk.FontSizeSM, Rows: 1,
		})
		ui.Spacer(c).Grow(1)
		next := on
		sw := choice.Switch(c, &next, choice.SwitchProps{Size: lobetheme.Small})
		sw.Label("提示音").Tooltip("新消息到达时播放提示音")
		if next != on {
			a.saveNotifyPref(toastNotifications, func() error {
				return a.notifPrefs().setSound(next)
			})
		}
	})
}

// notificationNativeToggle 是「原生通知」开关。平台不支持时只写一句不可用，
// 不给一个点了没反应的开关；可用时是一个小号 Switch，切换结果落回偏好文件。
func (a *app) notificationNativeToggle(c *ui.Context) {
	tk := lobetheme.TokensOf(c)
	if a.nativeNotifier() == nil {
		display.Text(c, "原生通知不可用", display.TextProps{
			Type: display.TextSecondary, FontSize: tk.FontSizeSM, Rows: 1,
		})
		return
	}
	on := a.notifPrefs().notificationEnabled()
	ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
		display.Text(c, "原生通知", display.TextProps{
			Type: display.TextSecondary, FontSize: tk.FontSizeSM, Rows: 1,
		})
		ui.Spacer(c).Grow(1)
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
