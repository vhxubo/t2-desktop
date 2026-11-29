package main

import "time"

// 消息列表按天分组：今天 / 昨天 / 更早。同一批消息连着读时，日期只在新的一天
// 开头出现一次，而不是每条都重复一遍「3 天前」；相对时间仍留在每行右端，
// 两个信息来源不互相顶替。分组只在已加载的列表内做，不改变分页归属。

const (
	notifGroupToday     = "今天"
	notifGroupYesterday = "昨天"
	notifGroupEarlier   = "更早"
)

// parseNotificationTime 解析消息的创建时间。接口给的是 RFC3339，本机缓存与
// 测试里可能写成空格分隔的日期，两种都认；解析不了就交给「更早」。
func parseNotificationTime(raw string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// notificationDayGroup 把创建时间归到「今天 / 昨天 / 更早」。按本地日历日相减，
// 不用 24 小时的整倍数：早上 8 点与前一天 23 点的消息，小时数不到 24，但它们
// 确实分属两天。未知时间一律算「更早」，不会被错标成今天。
func notificationDayGroup(createdAt string, now time.Time) string {
	t, ok := parseNotificationTime(createdAt)
	if !ok {
		return notifGroupEarlier
	}
	if now.IsZero() {
		now = time.Now()
	}
	loc := now.Location()
	y, m, d := t.In(loc).Date()
	ny, nm, nd := now.In(loc).Date()
	offset := time.Date(ny, nm, nd, 0, 0, 0, 0, loc).
		Sub(time.Date(y, m, d, 0, 0, 0, 0, loc))
	switch days := int(offset.Hours() / 24); {
	case days <= 0:
		return notifGroupToday
	case days == 1:
		return notifGroupYesterday
	}
	return notifGroupEarlier
}

// notifListRow 是列表里真正要画的一行：head 非空时是日期分组标题，否则是
// 一条消息。分组标题与消息共用同一个 ui.List，滚动位置、键与无限滚动都不必
// 分成两套。
type notifListRow struct {
	head string
	item Item
}

// notificationListRows 把一页消息展开成「分组标题 + 消息」的行序列。列表按
// 时间倒序，所以每个分组只会出现一次；万一服务端顺序有变，重复的分组标题也
// 会被跳过，不会出现两个「今天」。
func notificationListRows(items []Item, now time.Time) []notifListRow {
	rows := make([]notifListRow, 0, len(items)+3)
	last := ""
	for _, it := range items {
		group := ""
		if it.Notif != nil {
			group = notificationDayGroup(it.Notif.CreatedAt, now)
		}
		if group != "" && group != last {
			rows = append(rows, notifListRow{head: group})
			last = group
		}
		rows = append(rows, notifListRow{item: it})
	}
	return rows
}
