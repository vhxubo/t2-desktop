package main

import (
	"strings"
	"sync"
	"time"
)

// 通知里「我自己做过的事」的本地记账。
//
// 通知接口只下发消息本身，不告诉我是否已经回过、表过态或打过赏；表态详情
// 里的 my_reactions 也只是服务端某一时刻的快照。这里把三种写操作成功的
// 结果按帖子 + 目标评论落盘，界面收起重开、甚至重启后仍能认出「我回过」。
//
// 落盘走共享的 localKV（cache/notify.json），按账号分键：账号名下只存一份
// 小字典，退出登录时随 feed 缓存一起清掉。内存里再放一层视图，避免每帧
// 渲染通知行都去反序列化 JSON。网络回包经 publish 回到 UI 线程后再写，
// 失败不记账——没发出去的东西不能显示成「已回复」。
//
// 同一个帖子 + 目标评论既能在通知里命中，也能在详情评论列表里命中：
// 所以这里也读详情缓存与还开着的详情里我写的评论，把能对上的挂到同一条通知下面。

const (
	notifActionPrefix       = "notify:"
	notifActionMaxTargets   = 200
	notifActionMaxReplies   = 20
	notifActionMaxReactions = 30
	notifActionMaxRewards   = 20
)

// localActionReply 是一条已经发送成功的回复。Reply 直接存解码后的评论，
// 界面要显示正文、时间与父评论引用都能用；Content 是响应没带正文时提交的
// 原文兜底（createReply 已经补过一次，这里再保底）。
type localActionReply struct {
	Reply   replyItem `json:"reply"`
	Content string    `json:"content,omitempty"`
	SavedAt time.Time `json:"saved_at"`
}

// localActionReward 是一笔成功的打赏，按笔留着，界面合计时加起来。
type localActionReward struct {
	Amount  int       `json:"amount"`
	SavedAt time.Time `json:"saved_at"`
}

// localNotificationActions 是同一目标下我做过的全部动作。
type localNotificationActions struct {
	Replies   []localActionReply  `json:"replies,omitempty"`
	Reactions []string            `json:"reactions,omitempty"` // 当前仍表着态的表情
	Rewards   []localActionReward `json:"rewards,omitempty"`
	UpdatedAt time.Time           `json:"updated_at,omitempty"`
}

// notificationActionStore 是磁盘内容在进程里的视图。mu 保护下面的字段：
// 无头测试的 publish 直接跑在网络协程里，界面帧也读同一份数据。
type notificationActionStore struct {
	mu      sync.Mutex
	user    string
	loaded  bool
	actions map[string]localNotificationActions
}

func (s *notificationActionStore) ensureLoaded(a *app) {
	user := a.notifActionUser()
	if s.loaded && s.user == user {
		return
	}
	s.user, s.loaded = user, true
	s.actions = make(map[string]localNotificationActions)
	if a.kv == nil {
		return
	}
	var data map[string]localNotificationActions
	if _, ok := a.kv.get(a.notifActionStoreKey(user), &data); ok {
		for key, v := range data {
			if validLocalActions(v) {
				s.actions[key] = v
			}
		}
	}
}

func validLocalActions(v localNotificationActions) bool {
	return len(v.Replies) > 0 || len(v.Reactions) > 0 || len(v.Rewards) > 0
}

func cloneLocalActions(v localNotificationActions) localNotificationActions {
	out := v
	out.Replies = append([]localActionReply(nil), v.Replies...)
	out.Reactions = append([]string(nil), v.Reactions...)
	out.Rewards = append([]localActionReward(nil), v.Rewards...)
	return out
}

// notifActionUser 是当前账号名（小写）；没有会话时退回 local 段，保证测试
// 与未登录时的本地数据也落在同一处，不会串到别的账号名下。
func (a *app) notifActionUser() string {
	name := ""
	if a.auth != nil {
		name = strings.ToLower(a.auth.username())
	}
	if name == "" {
		return localCacheSegment
	}
	return name
}

func (a *app) notifActionStoreKey(user string) string {
	return notifActionPrefix + user + ":actions"
}

// notificationActionTarget 把一条消息折成记账键：帖子 short_id 加目标评论。
// 三种动作共用同一个键，通知行才能把回复、表态与打赏一起显示。评论锚点优先
// 取 payload 的 commentId（表态 / 打赏接口认的就是它）；只在拿不到它时才退回
// 快捷回复的目标评论——提及帖子正文时 replyTarget 是顶层，但 payload 里的
// commentId 仍可能是被提及的那条，两种口径不能各存一份。
func notificationActionTarget(n *notification, v notificationView) (string, string) {
	if t, ok := notificationInteractBase(n); ok && t.ShortID != "" {
		return t.ShortID, t.CommentID
	}
	if v.ReplyShortID != "" {
		return v.ReplyShortID, v.ReplyTarget.ID
	}
	return "", ""
}

func notificationActionKey(shortID, commentID string) string {
	if shortID == "" {
		return ""
	}
	return shortID + "|" + commentID
}

// notifActionsFor 读一份目标下面的记账。返回的是副本，界面帧可以放心遍历。
func (a *app) notifActionsFor(shortID, commentID string) localNotificationActions {
	key := notificationActionKey(shortID, commentID)
	if key == "" {
		return localNotificationActions{}
	}
	s := &a.notifActions
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureLoaded(a)
	return cloneLocalActions(s.actions[key])
}

// updateNotifActions 是三种写操作共用的落盘出口。fn 只在锁内改动副本，
// 成功后整份字典写回当前分片；没有内容时删掉这个目标，免得留下空记录。
func (a *app) updateNotifActions(shortID, commentID string, fn func(*localNotificationActions)) {
	key := notificationActionKey(shortID, commentID)
	if key == "" || a.kv == nil {
		return
	}
	s := &a.notifActions
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureLoaded(a)
	v := cloneLocalActions(s.actions[key])
	fn(&v)
	v.UpdatedAt = time.Now()
	if !validLocalActions(v) {
		delete(s.actions, key)
	} else {
		s.actions[key] = v
	}
	// 目标数有限：超了按最后改动时间丢掉最旧的，回复列表按写入顺序才漂亮，
	// 这里只动目标，不碰目标内部的三份列表。
	if len(s.actions) > notifActionMaxTargets {
		type item struct {
			key string
			at  time.Time
		}
		all := make([]item, 0, len(s.actions))
		for k, rec := range s.actions {
			all = append(all, item{key: k, at: rec.UpdatedAt})
		}
		for i := 1; i < len(all); i++ {
			for j := i; j > 0 && all[j].at.Before(all[j-1].at); j-- {
				all[j], all[j-1] = all[j-1], all[j]
			}
		}
		for _, old := range all[notifActionMaxTargets:] {
			delete(s.actions, old.key)
		}
	}
	logCacheWriteError(a.kv.put(a.notifActionStoreKey(s.user), s.actions, time.Now()))
}

// recordNotificationReply 把一条成功的回复记进本地。响应常只带 id 与楼层，
// 正文、作者、层级按提交时的内容补齐，挂到通知行下面时不用再猜。
func (a *app) recordNotificationReply(shortID, commentID string, created replyItem, content string) {
	if shortID == "" {
		return
	}
	if strings.TrimSpace(created.Content) == "" {
		created.Content = content
	}
	if created.Author == "" || created.Author == "匿名" {
		if name := a.auth.username(); name != "" {
			created.Author = name
			if created.Avatar == "" {
				created.Avatar = a.auth.avatarURL()
			}
		}
	}
	created.Children = nil
	created.HasChildren = false
	now := time.Now()
	a.updateNotifActions(shortID, commentID, func(v *localNotificationActions) {
		entry := localActionReply{Reply: created, Content: content, SavedAt: now}
		replaced := false
		for i := range v.Replies {
			if sameLocalReply(v.Replies[i], entry) {
				v.Replies[i] = entry
				replaced = true
				break
			}
		}
		if !replaced {
			v.Replies = append(v.Replies, entry)
		}
		if len(v.Replies) > notifActionMaxReplies {
			v.Replies = v.Replies[len(v.Replies)-notifActionMaxReplies:]
		}
	})
}

// localReplyText 是这条回复要显示的正文。响应没带正文时用提交的内容兜底。
func localReplyText(r localActionReply) string {
	if s := strings.TrimSpace(r.Content); s != "" {
		return s
	}
	return strings.TrimSpace(r.Reply.Content)
}

// sameLocalReply 判断两条本地回复是不是同一条：评论 id 优先；服务端偶尔
// 不给 id 或本地记的是乐观副本时，退回「作者 + 正文 + 挂载点」比较。这条
// 判断同时用在写入去重与展示去重上，避免同一条回复在通知里画出两遍。
//
// 挂载点可能只有一份副本带：通知快捷回复的 201 响应常常只回 id / 楼层 /
// 作者，没带 parentId、replyCommentId 与 createdAt，而详情缓存里的同一条
// 带全了。空值按「未知」处理，否则同一条回复会因为一边缺字段被当成两条。
func sameLocalReply(a, b localActionReply) bool {
	if id := strings.TrimSpace(a.Reply.ID); id != "" && id == strings.TrimSpace(b.Reply.ID) {
		return true
	}
	if localReplyText(a) == "" || localReplyText(b) == "" {
		return false
	}
	return a.Reply.Author == b.Reply.Author &&
		localReplyText(a) == localReplyText(b) &&
		sameReplyMount(a.Reply.ParentID, b.Reply.ParentID) &&
		sameReplyMount(a.Reply.ReplyCommentID, b.Reply.ReplyCommentID)
}

// sameReplyMount 比较挂载点；一边为空表示那份副本没带这个字段，不当成冲突。
func sameReplyMount(a, b string) bool {
	return a == "" || b == "" || a == b
}

// localReplyRicher 判断新副本是否比已留的那份更权威：带服务端 id 或时间的
// 副本能让通知行画出正确的相对时间；两边都不全时保留先到的本地记账。
func localReplyRicher(new, old localActionReply) bool {
	newID, oldID := strings.TrimSpace(new.Reply.ID), strings.TrimSpace(old.Reply.ID)
	if newID != "" && oldID == "" {
		return true
	}
	if oldID != "" && newID == "" {
		return false
	}
	return new.Reply.CreatedAt != "" && old.Reply.CreatedAt == ""
}

func (a *app) recordNotificationReaction(shortID, commentID, emoji string, mine bool) {
	if shortID == "" || emoji == "" {
		return
	}
	a.updateNotifActions(shortID, commentID, func(v *localNotificationActions) {
		kept := make([]string, 0, len(v.Reactions)+1)
		for _, e := range v.Reactions {
			if e != emoji {
				kept = append(kept, e)
			}
		}
		if mine {
			kept = append(kept, emoji)
		}
		if len(kept) > notifActionMaxReactions {
			kept = kept[len(kept)-notifActionMaxReactions:]
		}
		v.Reactions = kept
	})
}

// notifReactionsMine 返回这条目标上我仍表着态的表情。
func (a *app) notifReactionsMine(shortID, commentID string) []string {
	return append([]string(nil), a.notifActionsFor(shortID, commentID).Reactions...)
}

func (a *app) recordNotificationReward(shortID, commentID string, amount int) {
	if shortID == "" || amount <= 0 {
		return
	}
	a.updateNotifActions(shortID, commentID, func(v *localNotificationActions) {
		v.Rewards = append(v.Rewards, localActionReward{Amount: amount, SavedAt: time.Now()})
		if len(v.Rewards) > notifActionMaxRewards {
			v.Rewards = v.Rewards[len(v.Rewards)-notifActionMaxRewards:]
		}
	})
}

// mergeLocalNotifReactions 把本地记账里「我表过」的表情并进刚读到的表态
// 摘要：服务端快照可能没带 my_reactions，本地仍要点一下就能取消。
func (a *app) mergeLocalNotifReactions(s *notificationInteractState) {
	if s == nil {
		return
	}
	for _, emoji := range a.notifReactionsMine(s.target.ShortID, s.target.CommentID) {
		inStats := false
		for i := range s.stats {
			if s.stats[i].Emoji == emoji {
				s.stats[i].Mine = true
				if s.stats[i].Count < 1 {
					s.stats[i].Count = 1
				}
				inStats = true
				break
			}
		}
		if !inStats {
			s.stats = append(s.stats, reactionStat{Emoji: emoji, Count: 1, Mine: true})
		}
		inChoices := false
		for _, choice := range s.choices {
			if choice == emoji {
				inChoices = true
				break
			}
		}
		if !inChoices {
			s.choices = append(s.choices, emoji)
		}
	}
}

// localRepliesForNotification 汇总一条通知下面能挂上的「我的回复」：
// 本地记账里这条目标的回复，加上详情里同一帖、同一目标下我写的评论。详情
// 既看磁盘缓存，也看还开着的详情窗口——刚发完、还没来得及落盘的评论同样
// 能对上。
//
// 同一条评论可能同时出现在本地记账、详情缓存与多个详情窗口里，而且本地
// 副本的 id 未必和服务端一致（201 响应可能没带 id）。三处都用 sameLocalReply
// 比较，按 id 或正文身份去重，通知下面只显示一条。
func (a *app) localRepliesForNotification(n *notification, v notificationView) []localActionReply {
	shortID, commentID := notificationActionTarget(n, v)
	if shortID == "" {
		return nil
	}
	rec := a.notifActionsFor(shortID, commentID)
	out := make([]localActionReply, 0, len(rec.Replies)+4)
	addUnique := func(r localActionReply) {
		for i, have := range out {
			if !sameLocalReply(have, r) {
				continue
			}
			// 服务端副本的 id / 时间更全时替换乐观副本，通知行才能画出
			// 正确的时间；正文也以服务端为准。
			if localReplyRicher(r, have) {
				out[i] = r
			}
			return
		}
		out = append(out, r)
	}
	for _, r := range rec.Replies {
		addUnique(r)
	}
	viewer := a.auth.username()
	if viewer == "" {
		return out
	}
	// 评论锚点可能有两个：payload 里的 commentId，和快捷回复实际挂到的那条。
	// 提及正文时后者是顶层（空 id），两种评论都算「我的回复」。
	targets := []string{commentID}
	if v.ReplyTarget.ID != "" && v.ReplyTarget.ID != commentID {
		targets = append(targets, v.ReplyTarget.ID)
	}
	addMatching := func(replies []replyItem, at time.Time) {
		for _, r := range replies {
			if r.Author != viewer || !replyMatchesNotifTargets(r, targets) {
				continue
			}
			addUnique(localActionReply{Reply: r, Content: r.Content, SavedAt: at})
		}
	}
	if cached, ok := a.readCachedDetail(shortID); ok {
		addMatching(cached.Replies, cached.SavedAt)
	}
	for _, d := range a.liveDetailStates() {
		if d.shortID == shortID {
			addMatching(d.replyList, time.Now())
		}
	}
	return out
}

// replyMatchesNotifTarget 判断详情里的一条自己的评论是不是挂在通知指向的
// 同一条评论下。顶层评论只按帖子匹配（commentID 为空），嵌套回复则认真正
// 被回复的那条与挂载点，父评论不同的同层回复不挂上去。
func replyMatchesNotifTargets(r replyItem, ids []string) bool {
	for _, id := range ids {
		if id == "" {
			if r.ParentID == "" && r.ReplyCommentID == "" {
				return true
			}
			continue
		}
		if r.ReplyCommentID == id || r.ParentID == id {
			return true
		}
	}
	return false
}
