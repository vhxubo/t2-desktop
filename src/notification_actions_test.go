package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/lobehub/lobe-mygo/pkg/display"
)

// 同一目标下的回复 / 表态 / 打赏成功之后要落盘，重新建一份 app 仍能读回：
// 通知行的「我做过什么」不是只在内存里活到关窗。
func TestNotificationActionsPersist(t *testing.T) {
	dir := t.TempDir()
	login := func() *app {
		a := newApp(dir)
		if err := a.auth.storeToken(tokenData{
			AccessToken: "tok", TokenType: "Bearer", Username: "Reader",
		}); err != nil {
			t.Fatal(err)
		}
		return a
	}
	a := login()
	a.recordNotificationReply("AB12", "c1", replyItem{
		ID: "r1", Content: "收到", Author: "Reader", CreatedAt: "2026-11-30T10:00:00Z",
	}, "收到")
	a.recordNotificationReaction("AB12", "c1", "❤️", true)
	a.recordNotificationReward("AB12", "c1", 200)

	b := login()
	rec := b.notifActionsFor("AB12", "c1")
	if len(rec.Replies) != 1 || rec.Replies[0].Reply.ID != "r1" || rec.Replies[0].Content != "收到" {
		t.Errorf("回复没有落盘：%+v", rec.Replies)
	}
	if len(rec.Reactions) != 1 || rec.Reactions[0] != "❤️" {
		t.Errorf("表态没有落盘：%+v", rec.Reactions)
	}
	if len(rec.Rewards) != 1 || rec.Rewards[0].Amount != 200 {
		t.Errorf("打赏没有落盘：%+v", rec.Rewards)
	}
	// 不同目标互不串数据。
	if other := b.notifActionsFor("AB12", "c2"); len(other.Replies)+len(other.Reactions)+len(other.Rewards) != 0 {
		t.Errorf("另一条目标不该有记账：%+v", other)
	}
}

// 退出登录要清掉这个账号名下的本地记账，下一个账号不该看到上一账号的回复。
func TestNotificationActionsClearedOnLogout(t *testing.T) {
	a := newApp(t.TempDir())
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer", Username: "reader"}); err != nil {
		t.Fatal(err)
	}
	a.recordNotificationReply("AB12", "c1", replyItem{ID: "r1", Content: "收到"}, "收到")
	var before map[string]localNotificationActions
	if _, ok := a.kv.get(a.notifActionStoreKey("reader"), &before); !ok {
		t.Fatal("记账没有落盘")
	}
	a.logoutAccount()
	waitFor(t, func() bool {
		var after map[string]localNotificationActions
		_, ok := a.kv.get(a.notifActionStoreKey("reader"), &after)
		return !ok
	}, "退出登录没有清掉本地记账")
}

// 取消表态要把本地的高亮一起去掉；服务端确认失败时不调用记账函数，草稿与
// 本地状态都保留。这里只验成功路径的双向切换。
func TestNotificationReactionRecordToggle(t *testing.T) {
	a := newApp(t.TempDir())
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer"}); err != nil {
		t.Fatal(err)
	}
	a.recordNotificationReaction("AB12", "c1", "🎉", true)
	if got := a.notifReactionsMine("AB12", "c1"); len(got) != 1 || got[0] != "🎉" {
		t.Fatalf("添加表态后本地状态不对：%v", got)
	}
	a.recordNotificationReaction("AB12", "c1", "🎉", false)
	if got := a.notifReactionsMine("AB12", "c1"); len(got) != 0 {
		t.Fatalf("取消表态后不该还表着态：%v", got)
	}
}

// 服务端返回的详情快照里没有 my_reactions 时，本地记账仍能补齐高亮，
// 并且把表情放进候选，用户再点一次就能取消。
func TestNotificationMergeLocalReactions(t *testing.T) {
	a := newApp(t.TempDir())
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer"}); err != nil {
		t.Fatal(err)
	}
	a.recordNotificationReaction("AB12", "", "❤️", true)
	s := &notificationInteractState{
		target:  notificationInteractTarget{ShortID: "AB12"},
		stats:   []reactionStat{{Emoji: "❤️", Count: 4}},
		choices: []string{"❤️", "🎉"},
	}
	a.mergeLocalNotifReactions(s)
	if !reactionMine(s.stats, "❤️") {
		t.Errorf("本地表过态的表情没有高亮：%+v", s.stats)
	}
	if s.stats[0].Count != 4 {
		t.Errorf("补齐高亮不该改写服务端计数：%+v", s.stats)
	}
}

// 详情缓存里我写的评论，只要挂在同一条目标下，就能挂到通知行下面；父评论
// 不同的同层回复不会误挂。
func TestNotificationActionsMatchDetailCache(t *testing.T) {
	a := newApp(t.TempDir())
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer", Username: "reader"}); err != nil {
		t.Fatal(err)
	}
	if err := a.kv.put(a.detailCacheKey("AB12"), cachedDetail{
		Topic: topicDetail{ShortID: "AB12"},
		Replies: []replyItem{
			{ID: "mine", Author: "reader", Content: "我在详情里回的", ParentID: "c1", ReplyCommentID: "c1"},
			{ID: "theirs", Author: "danny", Content: "别人的", ParentID: "c1", ReplyCommentID: "c1"},
			{ID: "elsewhere", Author: "reader", Content: "挂在别处", ParentID: "c9", ReplyCommentID: "c9"},
		},
		SavedAt: time.Now(),
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	n := &notification{ID: "n1", Type: "reply", Payload: mustObject(t,
		`{"postShortId":"AB12","commentId":"c1","commentLevel":1}`)}
	replies := a.localRepliesForNotification(n, notificationViewOf(n))
	if len(replies) != 1 || replies[0].Reply.ID != "mine" {
		t.Fatalf("详情评论匹配不对：%+v", replies)
	}
}

// 详情窗口里刚发出、还没落进磁盘缓存的评论也能挂到通知下面；同一个评论在
// 缓存与内存里都出现时只画一次。
func TestNotificationActionsMatchLiveDetail(t *testing.T) {
	a := newApp(t.TempDir())
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer", Username: "reader"}); err != nil {
		t.Fatal(err)
	}
	a.detail = &detailState{shortID: "AB12", replyList: []replyItem{
		{ID: "fresh", Author: "reader", Content: "刚发的", ParentID: "c1", ReplyCommentID: "c1"},
		{ID: "theirs", Author: "danny", Content: "别人的", ParentID: "c1", ReplyCommentID: "c1"},
	}}
	n := &notification{ID: "n1", Type: "reply", Payload: mustObject(t,
		`{"postShortId":"AB12","commentId":"c1","commentLevel":1}`)}
	replies := a.localRepliesForNotification(n, notificationViewOf(n))
	if len(replies) != 1 || replies[0].Reply.ID != "fresh" {
		t.Fatalf("内存详情里的评论没有挂上：%+v", replies)
	}
}

// 同一条回复同时出现在本地记账、详情缓存与两个详情窗口里（本地副本的
// id 甚至和服务端不一致）时，通知下面只画一条。
func TestNotificationMyReplyDeduplicatedAcrossSources(t *testing.T) {
	a := newApp(t.TempDir())
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer", Username: "reader"}); err != nil {
		t.Fatal(err)
	}
	// 本地记账里那条是乐观副本，没有服务端 id。
	a.recordNotificationReply("AB12", "c1", replyItem{
		Content: "同一条回复", Author: "reader", ParentID: "c1", ReplyCommentID: "c1",
	}, "同一条回复")
	if err := a.kv.put(a.detailCacheKey("AB12"), cachedDetail{
		Topic: topicDetail{ShortID: "AB12"},
		Replies: []replyItem{
			{ID: "server-id", Content: "同一条回复", Author: "reader", ParentID: "c1", ReplyCommentID: "c1"},
		},
		SavedAt: time.Now(),
	}, time.Now()); err != nil {
		t.Fatal(err)
	}
	a.detail = &detailState{shortID: "AB12", replyList: []replyItem{
		{ID: "server-id", Content: "同一条回复", Author: "reader", ParentID: "c1", ReplyCommentID: "c1"},
	}}
	n := &notification{ID: "n1", Type: "reply", Payload: mustObject(t,
		`{"postShortId":"AB12","commentId":"c1","commentLevel":1}`)}
	replies := a.localRepliesForNotification(n, notificationViewOf(n))
	if len(replies) != 1 {
		t.Fatalf("同一条回复不该出现多份：%+v", replies)
	}
	st := a.tabs[notificationTabIndex()]
	st.loaded, st.noMore = true, true
	st.items = []Item{{Key: n.ID, Notif: n}}
	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	if got := countTextContains(tt, "我的回复：同一条回复"); got != 1 {
		t.Fatalf("通知里应只显示一行自己的回复，实际 %d：%q", got, tt.Texts())
	}
}

// 真实复现：在通知里回一句（201 只带楼层，没带 id / 挂载点 / 时间），再打开
// 详情页把服务端那份完整评论写进缓存，回到通知页只能画一行。两份副本的
// id 与时间不同，去重要按正文身份认，且显示带时间的权威副本。
func TestNotificationReplyAfterDetailShownOnce(t *testing.T) {
	a := newApp(t.TempDir())
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer", Username: "reader"}); err != nil {
		t.Fatal(err)
	}
	// 通知快捷回复记下的乐观副本：服务端 201 只确认了写入。
	a.recordNotificationReply("AB12", "c1", replyItem{
		Author: "reader", Floor: 2,
	}, "我回的一句话")

	// 打开详情页后缓存里是同一条评论的服务端副本，字段更全、id 也不同。
	createdAt := time.Now().UTC().Format(time.RFC3339)
	if err := a.kv.put(a.detailCacheKey("AB12"), cachedDetail{
		Topic: topicDetail{ShortID: "AB12"},
		Replies: []replyItem{
			{ID: "server-id", Author: "reader", Content: "我回的一句话",
				CreatedAt: createdAt, ParentID: "c1", ReplyCommentID: "c1"},
		},
		SavedAt: time.Now(),
	}, time.Now()); err != nil {
		t.Fatal(err)
	}

	n := &notification{ID: "n1", Type: "reply", IsRead: true,
		FromUser: mustObject(t, `{"username":"alice"}`),
		Payload:  mustObject(t, `{"postShortId":"AB12","commentId":"c1","commentLevel":1}`)}
	v := notificationViewOf(n)
	replies := a.localRepliesForNotification(n, v)
	if len(replies) != 1 {
		t.Fatalf("同一条回复不该有多份：%+v", replies)
	}
	if replies[0].Reply.ID != "server-id" {
		t.Errorf("应保留字段更全的服务端副本：%+v", replies[0])
	}

	st := a.tabs[notificationTabIndex()]
	st.loaded, st.noMore = true, true
	st.items = []Item{{Key: n.ID, Notif: n}}
	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	if got := countTextContains(tt, "我的回复：我回的一句话"); got != 1 {
		t.Fatalf("通知里应只显示一行自己的回复，实际 %d：%q", got, tt.Texts())
	}
	if !hasText(tt, " · 刚刚") {
		t.Errorf("应显示服务端副本上的时间：%q", tt.Texts())
	}
}

// 重复提交同一条回复（例如补授权后重发）不该在本地堆出多条。
func TestNotificationReplyRecordDeduplicates(t *testing.T) {
	a := newApp(t.TempDir())
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer", Username: "reader"}); err != nil {
		t.Fatal(err)
	}
	created := replyItem{ID: "r1", Content: "收到", Author: "reader", ParentID: "c1", ReplyCommentID: "c1"}
	a.recordNotificationReply("AB12", "c1", created, "收到")
	a.recordNotificationReply("AB12", "c1", created, "收到")
	rec := a.notifActionsFor("AB12", "c1")
	if len(rec.Replies) != 1 {
		t.Fatalf("同一条回复记了多份：%+v", rec.Replies)
	}
}

// 两份副本的 id / 作者 / 挂载点都不同，但屏幕上那行字完全一样时，也只画一次。
func TestNotificationMyReplyDeduplicatesByRenderedText(t *testing.T) {
	replies := []localActionReply{
		{Reply: replyItem{Content: "完全一样的文字", Author: "reader"}},
		{Reply: replyItem{ID: "server-id", Content: "完全一样的文字", Author: "Reader", ParentID: "c9"}},
	}
	if notificationMyReplyLineText(replies[0]) != notificationMyReplyLineText(replies[1]) {
		t.Fatal("测试前提不成立：两行渲染文字不一致")
	}
	tt := ui.NewTester(func(c *ui.Context) {
		shown := make(map[string]bool, len(replies))
		for _, r := range replies {
			line := notificationMyReplyLineText(r)
			if line == "" || shown[line] {
				continue
			}
			shown[line] = true
			display.Text(c, line, display.TextProps{FontSize: 11}).Label(line)
		}
	}, 400, 120)
	tt.Frame()
	if got := countTextContains(tt, "我的回复：完全一样的文字"); got != 1 {
		t.Fatalf("相同文字只应画一行，实际 %d：%q", got, tt.Texts())
	}
}

// 真实路径复现：在详情里回复成功，重拉把权威评论写回详情缓存后，再看对应
// 通知——本地记账、详情缓存、活着的详情三处都能找到这条评论，只能画一行。
func TestNotificationReplyFromDetailShownOnce(t *testing.T) {
	page1 := `{"items":[
		{"id":"c1","content":"第一楼","floor":1,"author":{"username":"alice"}},
		{"id":"new1","content":"详情里回的","created_at":"2026-12-01T10:00:00.000Z",
		 "parent":{"id":"c1"},"reply_comment_id":"c1","author":{"username":"reader"}}
	],"total":2,"page":1,"limit":100,"total_pages":1}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprint(w, envelopeJSON(`{"id":"new1","content":"详情里回的","created_at":"2026-12-01T10:00:00.000Z","parent":{"id":"c1"},"reply_comment_id":"c1","author":{"username":"reader"}}`))
			return
		}
		_, _ = fmt.Fprint(w, envelopeJSON(page1))
	}))
	defer srv.Close()

	a := newApp(t.TempDir())
	if err := a.auth.storeToken(tokenData{
		AccessToken: "tok", TokenType: "Bearer", Username: "reader",
		Scope: "read profile read:me write:comment",
	}); err != nil {
		t.Fatal(err)
	}
	a.autoLoad = true
	a.client = &Client{HTTP: srv.Client(), Base: srv.URL + "/api", Auth: a.auth}
	a.detail = &detailState{
		shortID: "AB12",
		topic:   &topicDetail{ShortID: "AB12", Title: "标题"},
		draft:   "详情里回的",
		replyTo: replyTarget{ID: "c1", Level: 1},
	}
	posted := make(chan struct{})
	a.onReplyPosted = func(replyItem, error) { close(posted) }
	a.submitReply()
	select {
	case <-posted:
	case <-time.After(5 * time.Second):
		t.Fatal("详情回复超时")
	}
	waitFor(t, func() bool {
		c, ok := a.readCachedDetail("AB12")
		return ok && replyIndexByID(c.Replies, "new1") >= 0
	}, "详情缓存没有写进刚发的回复")

	st := a.tabs[notificationTabIndex()]
	st.loaded, st.noMore = true, true
	st.items = []Item{{Key: "n1", Notif: &notification{
		ID: "n1", Type: "reply", IsRead: true,
		FromUser: mustObject(t, `{"username":"alice"}`),
		Payload:  mustObject(t, `{"postShortId":"AB12","commentId":"c1","commentLevel":1}`),
	}}}
	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	if got := countTextContains(tt, "我的回复：详情里回的"); got != 1 {
		t.Fatalf("详情回复在通知里应只显示一次，实际 %d：%q", got, tt.Texts())
	}
}

// 完整链路：已读消息也能回复；点发送后必须等接口成功才在正文下面出现
// 「我的回复」——在途和失败都不该画出来。
func TestNotificationQuickReplyShowsOwnReplyAfterSuccess(t *testing.T) {
	received := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/replies"):
			_, _ = io.ReadAll(r.Body)
			close(received)
			<-release
			w.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprint(w, envelopeJSON(`{"id":"r1","author":{"username":"reader"}}`))
		case strings.HasSuffix(r.URL.Path, "/notifications/read"):
			_, _ = fmt.Fprint(w, envelopeJSON(`{"ok":true}`))
		default:
			t.Errorf("意外请求：%s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	a := newApp(t.TempDir())
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer", Username: "reader"}); err != nil {
		t.Fatal(err)
	}
	a.client = &Client{HTTP: srv.Client(), Base: srv.URL + "/api", Auth: a.auth}
	a.unreadLoading = true
	st := a.tabs[notificationTabIndex()]
	st.loaded = true
	st.noMore = true
	st.total, st.totalPages, st.page = 1, 1, 1
	st.items = []Item{{Key: "n1", Notif: &notification{
		ID: "n1", Type: "reply", IsRead: true,
		FromUser: mustObject(t, `{"username":"alice"}`),
		Payload:  mustObject(t, `{"postShortId":"abc12345","commentId":"c1","commentLevel":1}`),
	}}}

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	if err := tt.Click("快捷回复"); err != nil {
		t.Fatalf("已读消息找不到快捷回复：%v（%q）", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("快捷回复内容"); err != nil {
		t.Fatal(err)
	}
	tt.Type("本地记账")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatal(err)
	}

	select {
	case <-received:
	case <-time.After(5 * time.Second):
		t.Fatal("回复请求超时")
	}
	tt.Frame()
	if hasText(tt, "我的回复") {
		t.Fatalf("接口还没成功就不该显示自己的回复：%q", tt.Texts())
	}
	close(release)
	waitFor(t, func() bool { return !st.quickReplyPosting }, "回复没有收尾")
	tt.Frame()
	if n := countTextContains(tt, "我的回复：本地记账"); n != 1 {
		t.Fatalf("自己的回复应只显示一次，实际 %d 次：%q", n, tt.Texts())
	}
}

func hasText(tt *ui.Tester, part string) bool {
	return countTextContains(tt, part) > 0
}

func countTextContains(tt *ui.Tester, part string) int {
	n := 0
	for _, s := range tt.Texts() {
		if strings.Contains(s, part) {
			n++
		}
	}
	return n
}

// 表态与打赏成功后同样在本地留痕，通知行下面能看到摘要；失败路径由各自的
// 服务端测试覆盖（不调用 record*，自然不会画出来）。
func TestNotificationInteractRecordsLocally(t *testing.T) {
	s, srv := newNotifInteractServer(t)
	a, st := notifInteractTestApp(t, srv, notifInteractReply)
	done := make(chan error, 2)
	a.onInteractDone = func(err error) { done <- err }
	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()

	if err := tt.Click("快速表态"); err != nil {
		t.Fatal(err)
	}
	waitNotifReady(t, st)
	tt.Frame()
	if err := tt.Click("选择表情 ❤️"); err != nil {
		t.Fatal(err)
	}
	if err := waitInteract(t, done); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.notifReactionsMine("AB12", "c1"); len(got) != 1 || got[0] != "❤️" {
		t.Fatalf("表态没有记到本地：%v", got)
	}
	if !hasText(tt, "我的表态：❤️") {
		t.Errorf("通知行没有显示我的表态：%q", tt.Texts())
	}

	if err := tt.Click("快速打赏"); err != nil {
		t.Fatal(err)
	}
	waitNotifReady(t, st)
	tt.Frame()
	if err := tt.Click("打赏 100 金币"); err != nil {
		t.Fatal(err)
	}
	if err := waitInteract(t, done); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !hasText(tt, "已打赏 100 金币") {
		t.Errorf("通知行没有显示我的打赏：%q", tt.Texts())
	}
	s.last() // 确保写请求确实发出去（server 记录了路径与请求体）
}
