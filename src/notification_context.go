package main

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

// 通知里的「原评论」：回复类消息说的是「谁回了你」，被回复的那条评论本身不在
// 通知 payload 里。这里按帖子在后台补拉一次评论列表，从「对方那条回复」的
// parent 里取到原评论正文，缓存起来给卡片做引用块。
//
// 约束：
//   - 只在卡片真的渲染一条回复消息时才发起，且同一个帖子同一时刻只有一次
//     在途请求；两个窗口、同一帖的几条消息共用这一份结果。
//   - 先看第 1 页，找不到再看最后一页：扁平列表按时间序，刚发生的回复通常在
//     末尾。两页都没有就放弃，不逐页翻完整个帖子。
//   - 拉不到就不显示引用块——通知本身仍然完整，不因为补拉失败而少内容。

const (
	// notificationThreadKeep 是缓存的条目上限：超了整份清空，最常看的总是
	// 最近打开的这几个帖子。
	notificationThreadKeep = 600
	// notificationThreadTimeout 是单次补拉的超时，与详情页加载同一量级。
	notificationThreadTimeout = 20 * time.Second
)

// notifComment 是一条评论的原文与作者名。
type notifComment struct {
	Content string
	Author  string
}

// notificationThreadCache 记住「帖子 + 评论 id → 评论原文」。asked 是已经有
// 结论的键（找到或确认没有），loading 是按帖子去重的在途标记。
type notificationThreadCache struct {
	mu      sync.Mutex
	byID    map[string]notifComment
	asked   map[string]bool
	loading map[string]bool
}

// notificationThreadKey 是缓存的键：同一帖子里的评论 id 才唯一。
func notificationThreadKey(shortID, commentID string) string {
	if shortID == "" || commentID == "" {
		return ""
	}
	return shortID + "/" + commentID
}

// notifThreadStore 取（首次调用时建）缓存。只在 UI 线程调用。
func (a *app) notifThreadStore() *notificationThreadCache {
	if a.notifThread == nil {
		a.notifThread = &notificationThreadCache{
			byID:    map[string]notifComment{},
			asked:   map[string]bool{},
			loading: map[string]bool{},
		}
	}
	return a.notifThread
}

// notificationCommentOf 查一条评论的原文。第二个返回值表示「已经有结论」：
// 假表示还没拉过（调用方据此发起补拉），真而原文为空表示拉过但没找到。
func (a *app) notificationCommentOf(shortID, commentID string) (notifComment, bool) {
	key := notificationThreadKey(shortID, commentID)
	if key == "" {
		return notifComment{}, true
	}
	c := a.notifThreadStore()
	c.mu.Lock()
	defer c.mu.Unlock()
	if got, ok := c.byID[key]; ok {
		return got, true
	}
	return notifComment{}, c.asked[key]
}

// ensureNotificationComment 在后台补拉这条消息所在帖子的评论。它按帖子去重：
// 同一帖的多条回复只发一次请求，结果落地后经 publish 让通知窗口重画一次。
func (a *app) ensureNotificationComment(shortID, commentID string) {
	key := notificationThreadKey(shortID, commentID)
	if key == "" || a.client == nil {
		return
	}
	c := a.notifThreadStore()
	c.mu.Lock()
	if c.asked[key] || c.loading[shortID] {
		c.mu.Unlock()
		return
	}
	c.loading[shortID] = true
	c.mu.Unlock()
	client := a.client

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), notificationThreadTimeout)
		defer cancel()
		found := map[string]notifComment{}
		if items, totalPages, err := client.fetchNotificationThread(ctx, shortID, 1); err == nil {
			collectThreadComments(found, shortID, items)
			if _, hit := found[key]; !hit && totalPages > 1 {
				// 扁平列表按时间序：新回复在最后一页。两页都没命中就收手，
				// 不为了引用块把整栋楼翻一遍。
				if more, _, err := client.fetchNotificationThread(ctx, shortID, totalPages); err == nil {
					collectThreadComments(found, shortID, more)
				}
			}
		}
		a.publish(func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			for k, v := range found {
				c.byID[k] = v
			}
			if len(c.byID) > notificationThreadKeep {
				clear(c.byID)
			}
			delete(c.loading, shortID)
			// 失败也记一笔：窗口里每帧都会问一次，不记就会一直重发同一个
			// 失败的请求；用户点「刷新」时再放开（见 forgetNotificationComments）。
			c.asked[key] = true
		})
	}()
}

// forgetNotificationComments 清掉「已经问过」的标记，让刷新时重新补拉原评论；
// 已经拉到的原文留在缓存里，不重复请求。用户主动刷新时调用。
func (a *app) forgetNotificationComments() {
	if a.notifThread == nil {
		return
	}
	a.notifThread.mu.Lock()
	defer a.notifThread.mu.Unlock()
	clear(a.notifThread.asked)
}

// collectThreadComments 把一页评论里能用来做引用的都记下来：评论自己的原文，
// 以及它 parent 的原文（原评论正是从这里来的）。
func collectThreadComments(dst map[string]notifComment, shortID string, items []notifThreadEntry) {
	for _, it := range items {
		if key := notificationThreadKey(shortID, it.ID); key != "" && it.Content != "" {
			dst[key] = notifComment{Content: it.Content, Author: it.Author}
		}
		if it.ParentID == "" || it.ParentContent == "" {
			continue
		}
		if key := notificationThreadKey(shortID, it.ParentID); key != "" {
			dst[key] = notifComment{Content: it.ParentContent, Author: it.ParentAuthor}
		}
	}
}

// notifThreadEntry 是补拉时真正用得到的那几个字段。它不复用 replyItem：
// 那边只保留父评论的 60 字摘要，引用块要的是完整原文。
type notifThreadEntry struct {
	ID, Content, Author                   string
	ParentID, ParentContent, ParentAuthor string
}

// fetchNotificationThread 拉一页扁平评论，返回这一页与总页数。
func (c *Client) fetchNotificationThread(ctx context.Context, shortID string, page int) ([]notifThreadEntry, int, error) {
	var items []notifThreadEntry
	var totalPages int
	_, err := withAuthRetry(c, ctx, func(token string) (struct{}, error) {
		d, err := c.getJSON(ctx, c.apiURL(repliesPath(shortID, page, true)), token)
		if err != nil {
			return struct{}{}, err
		}
		items, totalPages = decodeNotificationThread(d)
		return struct{}{}, nil
	})
	return items, totalPages, err
}

func decodeNotificationThread(d json.RawMessage) ([]notifThreadEntry, int) {
	o := asObject(d)
	if o == nil {
		// 无权访问与帖子不存在都回 200 + d:null，按「没有内容」处理。
		return nil, 0
	}
	var out []notifThreadEntry
	for _, raw := range rawArray(o["items"]) {
		it := asObject(raw)
		if it == nil {
			continue
		}
		e := notifThreadEntry{ID: it.str("id"), Content: it.str("content")}
		if a := it.sub("author"); a != nil {
			e.Author = a.str("username")
		}
		if p := it.sub("parent"); p != nil {
			e.ParentID = p.str("id")
			e.ParentContent = p.str("content")
			if a := p.sub("author"); a != nil {
				e.ParentAuthor = a.str("username")
			}
		}
		out = append(out, e)
	}
	return out, rawInt(o["total_pages"])
}
