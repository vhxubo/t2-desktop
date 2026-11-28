package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

/* ------------------------------------------------------------------
   已读接口：POST /v1/me/notifications/read
------------------------------------------------------------------ */

type readCall struct {
	method      string
	path        string
	body        string
	contentType string
	authorized  string
}

// readRecorder 记录每次已读请求，用来钉死路径、请求体与鉴权头。
func readRecorder(t *testing.T) (*httptest.Server, func() []readCall) {
	t.Helper()
	var mu sync.Mutex
	var calls []readCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, readCall{
			method:      r.Method,
			path:        r.URL.Path,
			body:        string(body),
			contentType: r.Header.Get("Content-Type"),
			authorized:  r.Header.Get("Authorization"),
		})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, envelopeJSON(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []readCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]readCall(nil), calls...)
	}
}

func readClient(srv *httptest.Server) *Client {
	return &Client{HTTP: srv.Client(), Base: srv.URL + "/api", bearer: func() string { return "tok" }}
}

// 单条 / 多条已读必须打到开放 API 的兼容端点，请求体字段名是 id（不是 ids）。
// 服务端会静默丢弃未知字段：写成 ids 就等于什么都没传，请求会退化成「全部已读」，
// 而且不报错——这个测试是唯一能拦住它的地方。
func TestMarkNotificationsReadRequest(t *testing.T) {
	srv, calls := readRecorder(t)
	c := readClient(srv)

	if err := c.markNotificationsRead(context.Background(), []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	got := calls()
	if len(got) != 1 {
		t.Fatalf("请求次数 = %d，期望 1", len(got))
	}
	call := got[0]
	if call.method != http.MethodPost || call.path != "/api/v1/me/notifications/read" {
		t.Errorf("请求 = %s %s，期望 POST /api/v1/me/notifications/read", call.method, call.path)
	}
	if call.body != `{"id":["a","b"]}` {
		t.Errorf("请求体 = %s，期望 {\"id\":[\"a\",\"b\"]}", call.body)
	}
	if call.contentType != "application/json" {
		t.Errorf("Content-Type = %q", call.contentType)
	}
	if call.authorized != "Bearer tok" {
		t.Errorf("Authorization = %q", call.authorized)
	}
	// 只允许一个键，且必须是 id：多写一个 ids 也会被静默丢弃。
	var body map[string]json.RawMessage
	if err := json.Unmarshal([]byte(call.body), &body); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["id"]; !ok || len(body) != 1 {
		t.Errorf("请求体字段必须是唯一的 id：%v", body)
	}
}

// 全部已读沿用「不带 body」的旧用法；{} 虽然也被接受，但没有必要冒多传字段的险。
func TestMarkAllNotificationsReadSendsNoBody(t *testing.T) {
	srv, calls := readRecorder(t)
	c := readClient(srv)

	if err := c.markAllNotificationsRead(context.Background()); err != nil {
		t.Fatal(err)
	}
	got := calls()
	if len(got) != 1 {
		t.Fatalf("请求次数 = %d，期望 1", len(got))
	}
	if got[0].path != "/api/v1/me/notifications/read" || got[0].body != "" {
		t.Errorf("全部已读请求 = %s body=%q，期望同路径且无 body", got[0].path, got[0].body)
	}
	if got[0].contentType != "" {
		t.Errorf("无 body 的请求不该声明 Content-Type：%q", got[0].contentType)
	}
}

// 空列表绝不能发请求：id: [] 会被服务端判成 400，且它不等于「全部已读」。
func TestMarkNotificationsReadSkipsEmpty(t *testing.T) {
	for _, ids := range [][]string{nil, {}, {"", "  "}} {
		srv, calls := readRecorder(t)
		if err := readClient(srv).markNotificationsRead(context.Background(), ids); err != nil {
			t.Fatalf("空列表不该出错：%v", err)
		}
		if got := calls(); len(got) != 0 {
			t.Errorf("id 列表 %v 发出了 %d 个请求", ids, len(got))
		}
	}
}

// 100 条是服务端上限：超过就分片，单条请求永远不超限。
func TestMarkNotificationsReadBatchesOverLimit(t *testing.T) {
	many := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = "id-" + strconv.Itoa(i)
		}
		return out
	}
	cases := []struct {
		name  string
		count int
		sizes []int
	}{
		{"100 条", 100, []int{100}},
		{"101 条", 101, []int{100, 1}},
		{"250 条", 250, []int{100, 100, 50}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, calls := readRecorder(t)
			if err := readClient(srv).markNotificationsRead(context.Background(), many(tc.count)); err != nil {
				t.Fatal(err)
			}
			got := calls()
			if len(got) != len(tc.sizes) {
				t.Fatalf("分片数 = %d，期望 %d", len(got), len(tc.sizes))
			}
			seen := 0
			for i, call := range got {
				var body struct {
					ID []string `json:"id"`
				}
				if err := json.Unmarshal([]byte(call.body), &body); err != nil {
					t.Fatal(err)
				}
				if len(body.ID) != tc.sizes[i] {
					t.Errorf("第 %d 片 = %d 条，期望 %d", i, len(body.ID), tc.sizes[i])
				}
				seen += len(body.ID)
			}
			if seen != tc.count {
				t.Errorf("共提交 %d 条，期望 %d", seen, tc.count)
			}
		})
	}
}

func TestNotificationReadBatches(t *testing.T) {
	batches := notificationReadBatches([]string{" b ", "a", "b", "c", "a", ""})
	if len(batches) != 1 || len(batches[0]) != 3 {
		t.Fatalf("去重后应只剩 3 条：%v", batches)
	}
	want := []string{"b", "a", "c"}
	for i := range want {
		if batches[0][i] != want[i] {
			t.Fatalf("去重后 = %v，期望 %v（保持原顺序）", batches[0], want)
		}
	}
	// 空输入返回 nil：调用方据此完全不发请求。
	if got := notificationReadBatches([]string{"", " "}); got != nil {
		t.Errorf("空输入应返回 nil：%v", got)
	}
}

/* ------------------------------------------------------------------
   消息 → 展示字段（对齐参考扩展的 describeNotification）
------------------------------------------------------------------ */

func mustObject(t *testing.T, raw string) object {
	t.Helper()
	var o object
	if err := json.Unmarshal([]byte(raw), &o); err != nil {
		t.Fatalf("测试数据不是对象：%v", err)
	}
	return o
}

func TestNotificationViewReplyTarget(t *testing.T) {
	n := decodeNotificationObject(mustObject(t, `{
		"id":"n1","type":"reply","is_read":false,"created_at":"2026-11-11T01:00:00Z",
		"from_user":{"username":"alice"},
		"payload":{"postShortId":"wEOIDnn","postNodeSlug":"social-observation",
			"commentId":"c1","postTitle":"社会观察","commentText":"说得对:feel_wronged:",
			"commentLevel":1}
	}`))
	if n == nil {
		t.Fatal("消息解码失败")
	}
	v := notificationViewOf(n)
	if v.TypeLabel != "回复" || v.Tone != "info" {
		t.Errorf("类型 = %q / %q", v.TypeLabel, v.Tone)
	}
	if v.ActorName != "alice" || v.ActorIsAlias {
		t.Errorf("操作者 = %q alias=%v", v.ActorName, v.ActorIsAlias)
	}
	if v.Action != "回复了你的评论" {
		t.Errorf("action = %q", v.Action)
	}
	if v.TargetTitle != "社会观察" {
		t.Errorf("目标标题 = %q", v.TargetTitle)
	}
	if v.TargetURL != "https://2libra.com/post/social-observation/wEOIDnn?commentId=c1" {
		t.Errorf("目标地址 = %q", v.TargetURL)
	}
	if v.Excerpt != "说得对" {
		t.Errorf("摘要 = %q（表情短码应被清掉）", v.Excerpt)
	}
}

// 只有一张图片的通知同样不该整段空白：正文里留下图片地址，消息中心与系统
// 通知都能展示。
func TestNotificationPureImageLinkExcerpt(t *testing.T) {
	n := decodeNotificationObject(mustObject(t, `{
		"id":"n1","type":"reply","is_read":false,"created_at":"2026-11-11T01:00:00Z",
		"from_user":{"username":"alice"},
		"payload":{"commentText":"![](https://r2.2libra.com/a.png)","commentLevel":1}
	}`))
	v := notificationViewOf(n)
	if v.Excerpt != "https://r2.2libra.com/a.png" {
		t.Errorf("纯图片通知摘要 = %q", v.Excerpt)
	}
}

// 只有表情的通知清完短码会整段空白，消息中心与系统通知都不能因此没有正文。
func TestNotificationPureEmojiExcerpt(t *testing.T) {
	n := decodeNotificationObject(mustObject(t, `{
		"id":"n1","type":"reply","is_read":false,"created_at":"2026-11-11T01:00:00Z",
		"from_user":{"username":"alice"},
		"payload":{"postShortId":"wEOIDnn","postTitle":"社会观察",
			"commentText":":feel_wronged:","commentLevel":1}
	}`))
	v := notificationViewOf(n)
	if v.Excerpt != ":feel_wronged:" {
		t.Errorf("纯表情通知摘要 = %q", v.Excerpt)
	}
	notice := notificationNative(n)
	if !strings.Contains(notice.Body, ":feel_wronged:") {
		t.Errorf("系统通知正文没有表情：%q", notice.Body)
	}
}

// 马甲头像在 payload 里，专属拼写与通用拼写都要认；只认一种会让头像变空。
func TestNotificationAliasAvatarFieldNames(t *testing.T) {
	for _, tc := range []struct {
		name, field, want string
	}{
		{"专属字段", "alias_avatar_url", "https://x/alias.png"},
		{"通用字段", "avatar_url", "https://x/generic.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := fmt.Sprintf(`{
				"id":"n1","type":"reply","is_read":false,"created_at":"2026-11-11T01:00:00Z",
				"from_user":{"username":"alice"},
				"payload":{"alias_name":"小号","postShortId":"abc","%s":%q}
			}`, tc.field, tc.want)
			n := decodeNotificationObject(mustObject(t, raw))
			if n == nil {
				t.Fatal("消息解码失败")
			}
			v := notificationViewOf(n)
			if !v.ActorIsAlias {
				t.Fatal("应当识别为马甲操作者")
			}
			if v.ActorAvatar != tc.want {
				t.Errorf("马甲头像 = %q，期望 %q", v.ActorAvatar, tc.want)
			}
		})
	}
}

func TestNotificationViewReactionAggregates(t *testing.T) {
	n := decodeNotificationObject(mustObject(t, `{
		"id":"n2","type":"reaction","payload":{"reactionType":"comment","related_id":"c9",
			"relations":[{"emoji":"👍","username":"a","avatar_url":"https://r2.2libra.com/a.png"},
				{"emoji":"👍","username":"b"}],
			"reactions":{"👍":3}}
	}`))
	v := notificationViewOf(n)
	if v.ActorName != "" {
		t.Errorf("表态是聚合事件，不该把 from_user 当操作者：%q", v.ActorName)
	}
	if v.Action != "表态了你的评论" {
		t.Errorf("action = %q", v.Action)
	}
	// 每种表情一条计数，人名单独去重一份：界面据此把表情合成一行、名字只写
	// 一次，不再按表情各套一对括号。
	if len(v.Reaction.Groups) != 1 || v.Reaction.Groups[0].Emoji != "👍" ||
		v.Reaction.Groups[0].Count != 3 {
		t.Errorf("表态计数 = %+v", v.Reaction.Groups)
	}
	if len(v.Reaction.People) != 2 ||
		v.Reaction.People[0].Name != "a" ||
		v.Reaction.People[0].Avatar != "https://r2.2libra.com/a.png" ||
		v.Reaction.People[1].Name != "b" {
		t.Errorf("表态人 = %+v", v.Reaction.People)
	}
	// relations 只点了两个人，计数说有三个：剩下的人用「等 3 人」带过。
	if got := notificationReactionText(v.Reaction); got != "👍3 @a、@b 等 3 人" {
		t.Errorf("表态汇总 = %q", got)
	}
	// related_id 是评论 id，但没有帖子 short_id 可拼：回到消息中心而不是
	// 拼出一个打不开的链接。
	if v.TargetURL != siteBaseURL+"/notifications" {
		t.Errorf("缺少帖子定位时应回到消息中心：%q", v.TargetURL)
	}
}

// 一条通知里只有一个人表态时，表情合并成一句、用户名只写一次：这正是
// 「👍1（@张三）· 😂1（@张三）」要消掉的样子。
func TestNotificationReactionMergesOnePerson(t *testing.T) {
	v := notificationViewOf(decodeNotificationObject(mustObject(t, `{
		"id":"n4","type":"reaction",
		"payload":{"reactionType":"post","postTitle":"一条帖子",
			"relations":[{"emoji":"👍","username":"jimmy"},
				{"emoji":"😂","username":"jimmy"}],
			"reactions":{"👍":1,"😂":1}}
	}`)))
	if got := notificationReactionText(v.Reaction); got != "👍 😂 @jimmy" {
		t.Errorf("一个人的两种表情应合并成一句：%q", got)
	}
	if len(v.Reaction.People) != 1 || v.Reaction.People[0].Name != "jimmy" {
		t.Errorf("表态人应去重：%+v", v.Reaction.People)
	}
	if others := notificationReactionOthers(v.Reaction, 1); others != 0 {
		t.Errorf("同一个人的两种表情不算「还有别人」：%d", others)
	}
	if v.Action != "表态了你的帖子" {
		t.Errorf("action = %q", v.Action)
	}
}

// 表态的人多于上限时：名字仍然只写一遍，多出来的人用「等 N 人」收尾。
func TestNotificationReactionOthersCapped(t *testing.T) {
	v := notificationViewOf(decodeNotificationObject(mustObject(t, `{
		"id":"n5","type":"reaction","payload":{"reactionType":"post",
			"relations":[{"emoji":"👍","username":"a"},{"emoji":"👍","username":"b"},
				{"emoji":"👍","username":"c"},{"emoji":"👍","username":"d"}],
			"reactions":{"👍":4}}
	}`)))
	names := v.Reaction.People
	if len(names) != 4 {
		t.Fatalf("四个人都该被点到：%+v", names)
	}
	if got := notificationReactionText(v.Reaction); got != "👍4 @a、@b、@c 等 4 人" {
		t.Errorf("表态汇总 = %q", got)
	}
	if others := notificationReactionOthers(v.Reaction, notificationReactionNamesMax); others != 4 {
		t.Errorf("还有别人时应按真实人数概括：%d", others)
	}
}

func TestNotificationViewFollowTarget(t *testing.T) {
	n := decodeNotificationObject(mustObject(t, `{
		"id":"n3","type":"follow","payload":{"followerUsername":"bob"}
	}`))
	v := notificationViewOf(n)
	if v.Action != "关注了你" || v.Tone != "primary" {
		t.Errorf("follow = %q / %q", v.Action, v.Tone)
	}
	if v.ActorName != "bob" {
		t.Errorf("操作者 = %q", v.ActorName)
	}
	if v.TargetURL != "https://2libra.com/user/bob/about" {
		t.Errorf("关注目标 = %q", v.TargetURL)
	}
}

func TestNotificationViewSystemAndReward(t *testing.T) {
	sys := notificationViewOf(decodeNotificationObject(mustObject(t, `{
		"id":"s1","type":"system","payload":{"error":"RSS 解析失败","feedUrl":"https://x/feed",
			"consecutiveFailures":3}
	}`)))
	if sys.Detail != "RSS 解析失败" || sys.DetailTone != "danger" {
		t.Errorf("系统消息 = %q / %q", sys.Detail, sys.DetailTone)
	}
	if len(sys.Meta) != 2 || !strings.Contains(sys.Meta[0], "RSS") {
		t.Errorf("系统消息 meta = %v", sys.Meta)
	}
	if sys.TargetURL != siteBaseURL+"/notifications" {
		t.Errorf("没有目标时回到消息中心：%q", sys.TargetURL)
	}

	reward := notificationViewOf(decodeNotificationObject(mustObject(t, `{
		"id":"r1","type":"get_reward","payload":{"rewardType":"post","amount":5}
	}`)))
	if reward.Action != "打赏了你的帖子" || reward.Detail != "+5 金币" {
		t.Errorf("打赏 = %q / %q", reward.Action, reward.Detail)
	}
	if reward.Excerpt != "" {
		t.Errorf("帖子打赏不该展示评论正文：%q", reward.Excerpt)
	}
}

func TestNotificationViewUnknownType(t *testing.T) {
	v := notificationViewOf(decodeNotificationObject(mustObject(t, `{
		"id":"u1","type":"mystery_new_type","payload":{}
	}`)))
	if v.Kind != "unknown" || v.Tone != "muted" || v.Action != "发来一条新消息" {
		t.Errorf("未知类型应退回「一条新消息」：%+v", v)
	}
	if v.TypeLabel != "mystery_new_type" {
		t.Errorf("未知类型标签 = %q", v.TypeLabel)
	}
}

func TestNotificationNativeNotice(t *testing.T) {
	n := decodeNotificationObject(mustObject(t, `{
		"id":"n1","type":"reply","payload":{"postShortId":"wEOIDnn","postNodeSlug":"social",
			"postTitle":"社会观察","commentText":"说得对"}
	}`))
	n.FromUser = mustObject(t, `{"username":"alice"}`)
	notice := notificationNative(n)
	if notice.Title != "@alice 回复了你" {
		t.Errorf("通知标题 = %q", notice.Title)
	}
	if !strings.Contains(notice.Body, "《社会观察》") || !strings.Contains(notice.Body, "说得对") {
		t.Errorf("通知正文 = %q", notice.Body)
	}
	if notice.ID != "t2-notification:n1" {
		t.Errorf("通知 id = %q", notice.ID)
	}
	if notice.Target != "https://2libra.com/post/social/wEOIDnn" {
		t.Errorf("点击目标 = %q", notice.Target)
	}
}

/* ------------------------------------------------------------------
   应用层：单条 / 已读本页 / 勾选批量的落账
------------------------------------------------------------------ */

func notificationApp(t *testing.T, srv *httptest.Server) (*app, *tabState) {
	t.Helper()
	a := newApp(t.TempDir())
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer"}); err != nil {
		t.Fatal(err)
	}
	a.autoLoad = true
	a.client = &Client{HTTP: srv.Client(), Base: srv.URL + "/api", Auth: a.auth}
	// 让 refreshUnread 直接返回：测试只关心已读落账，不额外拉未读数。
	a.unreadLoading = true
	a.unread = 2
	st := a.tabs[notificationTabIndex()]
	st.loaded = true
	st.total = 3
	st.items = []Item{
		{Key: "n1", Notif: &notification{ID: "n1", Type: "reply"}},
		{Key: "n2", Notif: &notification{ID: "n2", Type: "mention", IsRead: true}},
		{Key: "n3", Notif: &notification{ID: "n3", Type: "system"}},
	}
	return a, st
}

func waitNotificationsRead(t *testing.T, a *app, action func()) []string {
	t.Helper()
	done := make(chan []string, 1)
	a.onNotificationsRead = func(ids []string) { done <- ids }
	action()
	select {
	case ids := <-done:
		a.onNotificationsRead = nil
		return ids
	case <-time.After(5 * time.Second):
		t.Fatal("已读请求超时")
		return nil
	}
}

func TestMarkOneNotificationRead(t *testing.T) {
	srv, calls := readRecorder(t)
	a, st := notificationApp(t, srv)

	waitNotificationsRead(t, a, func() { a.markNotificationRead(toastMain, "n1") })

	if !st.items[0].Notif.IsRead {
		t.Error("单条已读没有落到本地行")
	}
	if st.items[2].Notif.IsRead {
		t.Error("别的消息被误标为已读")
	}
	got := calls()
	if len(got) != 1 || got[0].body != `{"id":["n1"]}` {
		t.Fatalf("单条已读请求 = %+v", got)
	}
}

// 「已读本页」只提交当前已加载的未读消息，已读的那条不重复提交。
func TestMarkLoadedNotificationsRead(t *testing.T) {
	srv, calls := readRecorder(t)
	a, st := notificationApp(t, srv)

	ids := waitNotificationsRead(t, a, func() { a.markLoadedNotificationsRead(toastMain) })
	if len(ids) != 2 {
		t.Fatalf("已读本页应提交 2 条：%v", ids)
	}
	if got := calls(); len(got) != 1 || got[0].body != `{"id":["n1","n3"]}` {
		t.Errorf("已读本页请求 = %+v", got)
	}
	for _, it := range st.items {
		if !it.Notif.IsRead {
			t.Errorf("消息 %s 仍是未读", it.Notif.ID)
		}
	}
	if a.unread != 0 {
		t.Errorf("本地未读数 = %d，期望 0", a.unread)
	}
}

// 「未读」筛选下读掉的消息留在原位、变成已读卡：正在读的那条不会突然消失
// 把视线顶走，总数照实减少；下一次刷新重拉时才真正从「未读」里移除。
func TestMarkReadKeepsRowInPlace(t *testing.T) {
	srv, _ := readRecorder(t)
	a, st := notificationApp(t, srv)
	st.filter = notificationFilterUnread
	st.total = 2

	waitNotificationsRead(t, a, func() { a.markNotificationRead(toastMain, "n1") })

	if len(st.items) != 3 {
		t.Fatalf("已读的卡片应留在原位：%d", len(st.items))
	}
	for _, it := range st.items {
		if it.Notif != nil && it.Notif.ID == "n1" && !it.Notif.IsRead {
			t.Error("这条消息应已在本地标为已读")
		}
	}
	if st.total != 1 {
		t.Errorf("总数 = %d，期望 1", st.total)
	}

	// 刷新时整份重拉：已读的条目不会再出现在「未读」的列表里。
	a.reloadNotifications()
	if len(st.items) != 0 {
		t.Errorf("刷新后应清空待拉取，实际还留着 %d 条", len(st.items))
	}
}

// 勾选批量：只提交勾中的、仍加载且未读的消息，顺序稳定；读掉后勾选清空。
func TestMarkSelectedNotificationsRead(t *testing.T) {
	srv, calls := readRecorder(t)
	a, st := notificationApp(t, srv)
	for _, id := range []string{"n3", "n1", "n2"} { // n2 已读，应被忽略
		setNotificationSelected(st, id, true)
	}

	if n := notificationSelectionCount(st); n != 2 {
		t.Fatalf("可提交的勾选数 = %d，期望 2", n)
	}
	ids := waitNotificationsRead(t, a, func() { a.markSelectedNotificationsRead(toastMain) })
	if len(ids) != 2 || ids[0] != "n1" || ids[1] != "n3" {
		t.Fatalf("勾选批量提交 = %v，期望 [n1 n3]", ids)
	}
	if got := calls(); len(got) != 1 || got[0].body != `{"id":["n1","n3"]}` {
		t.Errorf("勾选批量请求 = %+v", got)
	}
	if n := notificationSelectionCount(st); n != 0 {
		t.Errorf("读掉后勾选应清空：%d", n)
	}
}

// 连续点击同一条时只发一次请求。
func TestMarkNotificationReadCoalesces(t *testing.T) {
	srv, calls := readRecorder(t)
	a, _ := notificationApp(t, srv)

	done := make(chan struct{}, 1)
	a.onNotificationsRead = func([]string) { done <- struct{}{} }
	a.markNotificationRead(toastMain, "n1")
	a.markNotificationRead(toastMain, "n1")
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("已读请求超时")
	}
	if got := calls(); len(got) != 1 {
		t.Errorf("重复点击发起了 %d 个请求", len(got))
	}
}

/* ------------------------------------------------------------------
   界面：标题栏铃铛与通知窗口
----------------------------------------------------------------- */

// 标题栏的铃铛带着未读数值，侧边栏不再有「通知」页面入口。
func TestNotificationBellShowsUnreadCount(t *testing.T) {
	a := notificationWindowApp(t)

	tt := ui.NewTester(a.view, 1200, 800)
	tt.Frame()
	bell, ok := tt.Find("通知（2 条未读）")
	if !ok {
		t.Fatalf("标题栏没有带未读数的铃铛：%q", tt.Texts())
	}
	if bell.Y < 0 || bell.Y+bell.H > titleBarHeight || bell.H == 0 {
		t.Errorf("铃铛没有落在标题栏里：%v", bell)
	}
	if !tt.HasText("2") {
		t.Errorf("铃铛没有未读数值：%q", tt.Texts())
	}
	// 数值是叠在铃铛右下角的红色小圆点，而不是排在铃铛右边的另一个胶囊。
	badge, ok := tt.Find("2")
	if !ok {
		t.Fatalf("找不到未读数值：%q", tt.Texts())
	}
	if cx, cy := bell.X+bell.W/2, bell.Y+bell.H/2; badge.X+badge.W/2 < cx || badge.Y+badge.H/2 < cy {
		t.Errorf("未读角标 %v 不在铃铛 %v 的右下角", badge, bell)
	}
	if badge.X < bell.X || badge.Y < bell.Y ||
		badge.X+badge.W > bell.X+bell.W || badge.Y+badge.H > bell.Y+bell.H {
		t.Errorf("未读角标 %v 超出了铃铛 %v", badge, bell)
	}
	// 角标底色必须是红色：以数值为中心数一数 14×14 里的红色像素，太少
	// 说明底色没画上或沿用了主题的强调色。
	im := tt.Image()
	cx, cy := int(badge.X+badge.W/2), int(badge.Y+badge.H/2)
	red := 0
	for y := cy - 7; y <= cy+7; y++ {
		for x := cx - 7; x <= cx+7; x++ {
			if x < 0 || y < 0 || x >= im.Bounds().Dx() || y >= im.Bounds().Dy() {
				continue
			}
			c := im.RGBAAt(x, y)
			if c.R >= 0xb0 && c.G <= 0x60 && c.B <= 0x60 {
				red++
			}
		}
	}
	if red < 40 {
		t.Errorf("未读角标里的红色像素只有 %d 个，底色可能不是红色", red)
	}
	for _, text := range tt.Texts() {
		if text == "通知" {
			t.Errorf("侧边栏仍把「通知」当成页面入口：%q", tt.Texts())
			break
		}
	}
	// headless 没有主循环：点铃铛不能去碰 mygo 的窗口，也不该改主窗口的页面。
	a.autoLoad = false
	if err := tt.Click("通知（2 条未读）"); err != nil {
		t.Fatalf("点击铃铛失败：%v", err)
	}
	tt.Frame()
	if a.notifWin != nil {
		t.Error("headless 测试里不该创建通知窗口")
	}
	if a.pageName != "list" {
		t.Errorf("点铃铛不该切走主窗口的页面：%q", a.pageName)
	}
}

// 通知函数由 WhenReady 在 app 构建之后才装上；窗口与发送路径必须实时读它，
// 否则正式启动会误报不可用，新消息也弹不出系统通知。
func TestNativeNotifierInstalledAfterAppConstruction(t *testing.T) {
	b := testBook(t)
	a := newMainApp(b)
	b.app = a

	if a.nativeNotifier() != nil {
		t.Fatal("应用就绪前不该有平台通知函数")
	}

	var shown []nativeNotice
	b.notify = func(n nativeNotice) error {
		shown = append(shown, n)
		return nil
	}
	if a.nativeNotifier() == nil {
		t.Fatal("就绪后装上的通知函数没有传到界面状态")
	}

	a.showNotices([]nativeNotice{{ID: "N1", Title: "新回复", Target: "topic:1"}})
	if len(shown) != 1 || shown[0].ID != "N1" {
		t.Fatalf("系统通知没有送达：%+v", shown)
	}
	if got := a.noticeTarget("N1"); got != "topic:1" {
		t.Fatalf("通知点击目标没记住：%q", got)
	}
}

// 通知窗口是正文的阅读处：拿到多少正文就画多少行，不按 3 行截断。Texts()
// 里的文字即使被 MaxLines 裁掉也仍是全文，所以用元素高度来断言。
func TestNotificationShowsFullBody(t *testing.T) {
	a := notificationWindowApp(t)
	st := a.tabs[notificationTabIndex()]
	long := strings.Repeat("这是一段很长的评论正文，用来确认消息中心不会把它截成三行。", 12)
	n := &notification{
		ID: "n1", Type: "mention", IsRead: true,
		Payload: mustObject(t, `{"commentText":`+strconv.Quote(long)+`}`),
	}
	body := notificationViewOf(n).Excerpt
	if body == "" {
		t.Fatal("测试数据没有正文")
	}
	st.items = []Item{{Key: "n1", Notif: n}}
	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	r, ok := tt.Find(body)
	if !ok {
		t.Fatalf("找不到正文文本节点：%q", tt.Texts())
	}
	// 三行最多约 60 DIP；完整正文折行后应该远高于这个高度。
	if r.H < 120 {
		t.Errorf("正文被截断：高度只有 %.0f DIP", r.H)
	}
}

// 通知正文按评论同一套 Markdown 排版：强调、列表与配图都渲染出来，而不是把
// Markdown 标记原样显示成文字。配图点开进预览，不连带打开消息。
func TestNotificationBodyRendersMarkdown(t *testing.T) {
	a := notificationWindowApp(t)
	st := a.tabs[notificationTabIndex()]
	const image = "https://r2.2libra.com/attachments/notification-md.png"
	a.images.put(image, solidBitmap(80, 60, marker))
	content := "**重点**\n\n- 列表一\n- 列表二\n\n![配图](" + image + ")"
	n := &notification{
		ID: "n1", Type: "reply", IsRead: true,
		Payload: mustObject(t, `{"commentText":`+strconv.Quote(content)+`}`),
	}
	st.items = []Item{{Key: "n1", Notif: n}}
	page := a.pageName
	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	for _, want := range []string{"重点", "列表一", "列表二"} {
		if !tt.HasText(want) {
			t.Errorf("通知正文没有渲染出 %q：%q", want, tt.Texts())
		}
	}
	for _, raw := range []string{"**重点**", "![配图]"} {
		if tt.HasText(raw) {
			t.Errorf("通知正文原样显示了 Markdown 标记 %q：%q", raw, tt.Texts())
		}
	}
	if err := tt.Click("配图"); err != nil {
		t.Fatalf("点击通知正文里的配图失败：%v（%q）", err, tt.Texts())
	}
	if a.viewer == nil || !a.viewer.open {
		t.Error("通知正文里的配图没有打开预览")
	}
	if a.pageName != page {
		t.Errorf("点配图连带打开了消息：%q → %q", page, a.pageName)
	}
}

// 通知正文也可以点：点正文里的普通文字落到这条消息的目标，而不是被
// Markdown 自带的可选取层吃掉。正文里的配图、@提及与链接仍走各自的点击，
// 不连带打开消息（见 TestNotificationBodyRendersMarkdown）。
func TestNotificationBodyClickOpensTarget(t *testing.T) {
	a := notificationWindowApp(t)
	st := a.tabs[notificationTabIndex()]
	st.items = []Item{{Key: "r1", Notif: &notification{
		ID: "r1", Type: "reply", IsRead: true,
		FromUser: mustObject(t, `{"username":"alice"}`),
		Payload: mustObject(t, `{"postShortId":"wEOIDnn","postNodeSlug":"social",
			"postTitle":"社会观察","commentId":"c1","commentText":"这句正文也能点开消息"}`),
	}}}

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	if err := tt.Click("这句正文也能点开消息"); err != nil {
		t.Fatalf("点击通知正文失败：%v（%q）", err, tt.Texts())
	}
	if a.pageName != "detail" {
		t.Fatalf("点正文应跳到这条消息的目标，实际页面 %q", a.pageName)
	}
	if a.detail == nil || a.detail.shortID != "wEOIDnn" {
		t.Fatalf("没有打开正文对应的帖子：%+v", a.detail)
	}
	if a.detail.focusID != "c1" {
		t.Errorf("评论定位 = %q，期望 c1", a.detail.focusID)
	}
}

// 系统消息的正文落在 Detail 字段，同样不能被原来的两行上限截掉。
func TestNotificationShowsFullDetail(t *testing.T) {
	a := notificationWindowApp(t)
	st := a.tabs[notificationTabIndex()]
	long := strings.Repeat("系统消息正文很长，需要完整展示，不能被两行上限截断。", 10)
	st.items = []Item{{Key: "n1", Notif: &notification{
		ID: "n1", Type: "system", IsRead: true,
		Payload: mustObject(t, `{"message":`+strconv.Quote(long)+`}`),
	}}}
	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	r, ok := tt.Find(long)
	if !ok {
		t.Fatalf("找不到系统消息正文：%q", tt.Texts())
	}
	if r.H < 100 {
		t.Errorf("系统消息正文被截断：高度只有 %.0f DIP", r.H)
	}
}

// 通知窗口的 view 就是消息中心：标题栏、未读数、操作行、分段筛选与列表
// 全在这一个独立窗口里。
func TestNotificationWindowView(t *testing.T) {
	a := notificationWindowApp(t)

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	for _, want := range []string{
		"通知", "2 条未读",
		"全部已读", "已读本页 1", "已读选中 1", "刷新",
		"@dannyng", "提到了你", "这条是提及",
		"全部", "未读", "回复", "提及", "表态", "打赏",
		"原生通知不可用",
	} {
		if !tt.HasText(want) {
			t.Errorf("通知窗口缺少文案 %q：%q", want, tt.Texts())
		}
	}
	// 窗口有自己的标题栏按钮：最小化与关闭。
	for _, label := range []string{"最小化", "关闭"} {
		if _, ok := tt.Find(label); !ok {
			t.Errorf("通知窗口缺少「%s」按钮：%q", label, tt.Texts())
		}
	}
}

// 标题栏的未读数是一键筛选入口：点一下只看未读，再点回到全部，省得去下方
// 分段条里找「未读」。
func TestNotificationUnreadCountTogglesFilter(t *testing.T) {
	srv, _ := readRecorder(t)
	a := notificationWindowApp(t)
	a.client = readClient(srv)
	a.unreadLoading = true
	st := a.tabs[notificationTabIndex()]

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	if err := tt.Click("2 条未读"); err != nil {
		t.Fatalf("点不到未读数：%v（%q）", err, tt.Texts())
	}
	tt.Frame()
	if st.filter != notificationFilterUnread {
		t.Errorf("点未读数应切到「未读」筛选，实际 %d", st.filter)
	}
	if err := tt.Click("2 条未读"); err != nil {
		t.Fatalf("再点未读数失败：%v（%q）", err, tt.Texts())
	}
	tt.Frame()
	if st.filter != notificationFilterAll {
		t.Errorf("再点应回到「全部」筛选，实际 %d", st.filter)
	}
}

// Cmd/Ctrl+R 刷新当前列表：和浏览器一致的习惯，不必去够右上角的小刷新按钮。
func TestNotificationWindowRefreshShortcut(t *testing.T) {
	srv, calls := readRecorder(t)
	a := notificationWindowApp(t)
	a.client = readClient(srv)
	a.unreadLoading = true
	st := a.tabs[notificationTabIndex()]
	st.totalPages, st.noMore = 1, true // 别让无限滚动顺手再拉一页

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyR)

	waitFor(t, func() bool {
		for _, c := range calls() {
			if c.method == http.MethodGet && strings.Contains(c.path, notificationsPath) {
				return true
			}
		}
		return false
	}, "Cmd+R 没有刷新通知列表")
}

// 长列表要能一键回顶：状态行的「返回顶部」在顶部时禁用，滚下去后可用，点
// 一下回到最新的一条；Cmd/Ctrl+↑ 是同一个动作，不必去够按钮。
func TestNotificationBackToTop(t *testing.T) {
	a := notificationWindowApp(t)
	st := a.tabs[notificationTabIndex()]
	items := make([]Item, 0, 20)
	body := strings.Repeat("这是一段用来把列表撑得足够长的正文。", 5)
	for i := 0; i < 20; i++ {
		id := fmt.Sprintf("n%02d", i)
		items = append(items, Item{Key: id, Notif: &notification{
			ID: id, Type: "reply", IsRead: i > 0,
			Payload: mustObject(t, `{"commentText":`+strconv.Quote(body)+`}`),
		}})
	}
	st.items = items
	st.loaded = true
	st.total, st.totalPages, st.noMore = len(items), 1, true

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	if _, ok := tt.Find("返回顶部"); !ok {
		t.Fatalf("状态行没有「返回顶部」：%q", tt.Texts())
	}

	st.list.ScrollTo(6, ui.Start)
	tt.Frame()
	if first, _ := st.list.Visible(); first == 0 {
		t.Fatal("列表没有滚起来，测试前提不成立")
	}
	if err := tt.Click("返回顶部"); err != nil {
		t.Fatalf("点不到「返回顶部」：%v（%q）", err, tt.Texts())
	}
	tt.Frame()
	tt.Frame()
	if first, _ := st.list.Visible(); first != 0 {
		t.Errorf("点「返回顶部」后仍停在 %d，期望回到 0", first)
	}

	st.list.ScrollTo(6, ui.Start)
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyUp)
	tt.Frame()
	tt.Frame()
	if first, _ := st.list.Visible(); first != 0 {
		t.Errorf("Cmd+↑ 后仍停在 %d，期望回到 0", first)
	}
}

// 回复类消息要把被回复的原评论也画出来：通知里只有「对方说了什么」，原评论
// 按帖子补拉一次；同一帖的两条消息共用这一次请求。
func TestNotificationShowsParentComment(t *testing.T) {
	var mu sync.Mutex
	threadCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if !strings.Contains(r.URL.Path, "/replies") {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		threadCalls++
		mu.Unlock()
		_, _ = fmt.Fprint(w, `{"c":0,"d":{"items":[
			{"id":"c1","content":"我的原话：这条很值得讨论","author":{"username":"me"},
			 "parent":{"id":"p0","content":"更早的一条","author":{"username":"blogger"}}},
			{"id":"c2","content":"我同意你的看法","author":{"username":"alice"},
			 "parent":{"id":"c1","content":"我的原话：这条很值得讨论","author":{"username":"me"}}}
		],"total":2,"page":1,"limit":100,"total_pages":1}}`)
	}))
	defer srv.Close()

	a := notificationWindowApp(t)
	a.client = &Client{HTTP: srv.Client(), Base: srv.URL + "/api", bearer: func() string { return "tok" }}
	st := a.tabs[notificationTabIndex()]
	// 一页就到底：别让无限滚动在测试里顺手再拉一页通知，把卡片换掉。
	st.page, st.totalPages, st.noMore = 1, 1, true
	// 两条都是「回复了你的评论」：commentLevel 1，各带自己的 commentId。
	st.items = []Item{
		{Key: "n1", Notif: &notification{
			ID: "n1", Type: "reply",
			FromUser: mustObject(t, `{"username":"alice"}`),
			Payload: mustObject(t, `{"postShortId":"wEOIDnn","commentId":"c2",
				"commentLevel":1,"commentText":"我同意你的看法","postTitle":"一条帖子"}`),
		}},
		{Key: "n2", Notif: &notification{
			ID: "n2", Type: "reply", IsRead: true,
			FromUser: mustObject(t, `{"username":"bob"}`),
			Payload: mustObject(t, `{"postShortId":"wEOIDnn","commentId":"c1",
				"commentLevel":1,"commentText":"接着说","postTitle":"一条帖子"}`),
		}},
	}

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return threadCalls > 0
	}, "没有补拉原评论")
	// 等补拉结果落地（无头环境 publish 直接执行，这一帧之后即可读到）。
	deadline := time.Now().Add(3 * time.Second)
	for {
		tt.Frame()
		if tt.HasText("原评论") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("卡片里没有原评论引用块：%q", tt.Texts())
		}
	}
	for _, want := range []string{"原评论", "我的原话：这条很值得讨论", "@me"} {
		if !tt.HasText(want) {
			t.Errorf("原评论引用块缺少 %q：%q", want, tt.Texts())
		}
	}
	if !tt.HasText("我同意你的看法") {
		t.Errorf("回复正文不该被引用块挤掉：%q", tt.Texts())
	}
	mu.Lock()
	defer mu.Unlock()
	if threadCalls != 1 {
		t.Errorf("同一帖的两条消息补拉了 %d 次，期望共用一次", threadCalls)
	}
}

// 回复的是帖子本身（commentLevel 0）时没有原评论可引用，也不该为它多发请求。
func TestNotificationParentCommentSkipsPostReplies(t *testing.T) {
	var mu sync.Mutex
	threadCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/replies") {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		threadCalls++
		mu.Unlock()
		http.NotFound(w, r)
	}))
	defer srv.Close()

	a := notificationWindowApp(t)
	a.client = &Client{HTTP: srv.Client(), Base: srv.URL + "/api", bearer: func() string { return "tok" }}
	st := a.tabs[notificationTabIndex()]
	st.page, st.totalPages, st.noMore = 1, 1, true
	st.items = []Item{{Key: "n1", Notif: &notification{
		ID: "n1", Type: "reply",
		FromUser: mustObject(t, `{"username":"alice"}`),
		Payload: mustObject(t, `{"postShortId":"wEOIDnn","commentId":"c2",
			"commentLevel":0,"commentText":"回复你的帖子","postTitle":"一条帖子"}`),
	}}}

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	tt.Frame()
	mu.Lock()
	defer mu.Unlock()
	if threadCalls != 0 {
		t.Errorf("回复帖子不该补拉评论，实际发了 %d 次请求", threadCalls)
	}
	if tt.HasText("原评论") {
		t.Errorf("回复帖子不该出现原评论引用块：%q", tt.Texts())
	}
}

// notificationThreadRef 只对「说的是某条评论」的消息给出定位：回复帖子本身、
// 缺评论 id 或缺帖子 short_id 的消息都不补拉。
func TestNotificationThreadRef(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    bool
		short   string
		comment string
	}{
		{"回复某条评论", `{"postShortId":"abc12345","commentId":"c1","commentLevel":1}`, true, "abc12345", "c1"},
		{"回复整个帖子", `{"postShortId":"abc12345","commentId":"c1","commentLevel":0}`, false, "", ""},
		{"没有层级字段", `{"postShortId":"abc12345","commentId":"c1"}`, false, "", ""},
		{"缺评论 id", `{"postShortId":"abc12345","commentLevel":2}`, false, "", ""},
		{"缺帖子 short_id", `{"commentId":"c1","commentLevel":1}`, false, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := mustObject(t, tc.payload)
			short, comment, ok := notificationThreadRef(&notification{Type: "reply"}, p, "reply")
			if ok != tc.want || short != tc.short || comment != tc.comment {
				t.Errorf("= %q/%q/%v，期望 %q/%q/%v", short, comment, ok, tc.short, tc.comment, tc.want)
			}
		})
	}
}

// 一条消息是一张和列表同宽的卡片：勾选框与「标为已读」「快捷回复」两枚图标
// 动作都在卡头右侧，已读卡不再重复一排按钮，卡底也不再铺「打开原文」——
// 点卡片本身就是打开原文。一屏十几条消息时不会重复三遍同样的按钮。
func TestNotificationRowActionInsideCard(t *testing.T) {
	a := notificationWindowApp(t)
	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()

	unread, ok := tt.Find("打开消息：提到了你")
	if !ok {
		t.Fatalf("找不到未读消息卡片：%q", tt.Texts())
	}
	read, ok := tt.Find("打开消息：回复了你")
	if !ok {
		t.Fatalf("找不到已读消息卡片：%q", tt.Texts())
	}
	if unread.X != read.X || unread.W != read.W {
		t.Errorf("已读 / 未读卡片没有对齐：未读 %v，已读 %v", unread, read)
	}
	action, ok := tt.Find("标为已读")
	if !ok {
		t.Fatalf("未读消息上没有「标为已读」：%q", tt.Texts())
	}
	if action.X < unread.X || action.X+action.W > unread.X+unread.W {
		t.Errorf("「标为已读」落在卡片外面：按钮 %v，卡片 %v", action, unread)
	}
	if action.X < unread.X+unread.W/2 {
		t.Errorf("「标为已读」应在卡头右侧：按钮 %v，卡片 %v", action, unread)
	}
	if action.Y+action.H/2 > unread.Y+unread.H/2 {
		t.Errorf("「标为已读」应在卡头而不是卡底：按钮 %v，卡片 %v", action, unread)
	}
	if _, ok := tt.Find("打开原文"); ok {
		t.Error("卡底不该再重复一枚「打开原文」：点卡片本身就打开原文")
	}
}

// 消息是一条一张的卡片：相邻两张卡之间留出固定缝隙，用间距与描边区分条目，
// 而不是把高信息量的详情卡挤成一片。这里用几何钉住「卡片分区」。
func TestNotificationCardsAreSeparated(t *testing.T) {
	a := notificationWindowApp(t)
	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()

	unread, ok := tt.Find("打开消息：提到了你")
	if !ok {
		t.Fatalf("找不到未读消息卡片：%q", tt.Texts())
	}
	read, ok := tt.Find("打开消息：回复了你")
	if !ok {
		t.Fatalf("找不到已读消息卡片：%q", tt.Texts())
	}
	if unread.W != read.W {
		t.Errorf("两张卡宽度不一致：未读 %v，已读 %v", unread, read)
	}
	gap := read.Y - (unread.Y + unread.H)
	if gap < notifCardGap-1 || gap > notifCardGap+1 {
		t.Errorf("相邻卡片之间有 %vpx，期望约 %vpx：未读 %v，已读 %v", gap, notifCardGap, unread, read)
	}
}

// 未读行里的勾选框也在卡片内部：点它只改勾选，不会连带打开消息。
func TestNotificationCheckboxInsideCard(t *testing.T) {
	a := notificationWindowApp(t)
	st := a.tabs[notificationTabIndex()]
	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()

	card, ok := tt.Find("打开消息：提到了你")
	if !ok {
		t.Fatalf("找不到未读消息卡片：%q", tt.Texts())
	}
	box, ok := tt.Find("勾选这条消息")
	if !ok {
		t.Fatalf("未读消息上没有勾选框：%q", tt.Texts())
	}
	if box.X < card.X || box.X+box.W > card.X+card.W {
		t.Errorf("勾选框落在卡片外面：勾选框 %v，卡片 %v", box, card)
	}
	a.pageName = "list"
	if err := tt.Click("勾选这条消息"); err != nil {
		t.Fatalf("点不到勾选框：%v", err)
	}
	if a.pageName != "list" {
		t.Errorf("点勾选框不该打开消息：%q", a.pageName)
	}
	if st.notificationChecked("n1") {
		t.Error("点一下应当取消这条消息的勾选")
	}
}

// 点「标为已读」只标记这一条，不会连带打开消息卡片。
func TestNotificationReadActionDoesNotOpenCard(t *testing.T) {
	srv, calls := readRecorder(t)
	a := notificationWindowApp(t)
	a.autoLoad = true
	a.client = readClient(srv)
	// 已读落账之后 applyNotificationRead 会再校准一次未读数：那条 GET 是角标
	// 的正常刷新，不属于这次点击的断言，但也别让它和已读请求一起进 calls()。
	// 与 notificationApp 保持一致，把后台校准挡在测试请求记录之外。
	a.unreadLoading = true
	// 一页就到底：别让列表的无限滚动在测试里顺手再拉一页，把行换掉。
	st := a.tabs[notificationTabIndex()]
	st.page, st.totalPages, st.noMore = 1, 1, true
	read := make(chan []string, 1)
	a.onNotificationsRead = func(ids []string) { read <- ids }

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	a.pageName = "list"
	if err := tt.Click("标为已读"); err != nil {
		t.Fatalf("点不到「标为已读」：%v：%q", err, tt.Texts())
	}
	select {
	case ids := <-read:
		if len(ids) != 1 || ids[0] != "n1" {
			t.Errorf("只应标记这一条：%v", ids)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("点「标为已读」没有发起已读请求")
	}
	if a.pageName != "list" {
		t.Errorf("点「标为已读」不该打开消息：%q", a.pageName)
	}
	if got := calls(); len(got) != 1 || got[0].body != `{"id":["n1"]}` {
		t.Errorf("已读请求 = %+v", got)
	}
}

// 表态消息的界面：一个人的两种表情合并成一行，用户名只出现一次，不套括号。
func TestNotificationReactionRowNamesOnce(t *testing.T) {
	a := notificationWindowApp(t)
	st := a.tabs[notificationTabIndex()]
	st.items = []Item{{Key: "r1", Notif: &notification{
		ID: "r1", Type: "reaction",
		Payload: mustObject(t, `{"reactionType":"post","postTitle":"一条帖子",
			"relations":[{"emoji":"👍","username":"jimmy"},
				{"emoji":"😂","username":"jimmy"}],
			"reactions":{"👍":1,"😂":1}}`),
	}}}
	a.unread = 1

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	texts := tt.Texts()
	mentions := 0
	for _, text := range texts {
		mentions += strings.Count(text, "@jimmy")
		if strings.ContainsAny(text, "（）") {
			t.Errorf("表态不该套括号：%q", text)
		}
	}
	if mentions != 1 {
		t.Errorf("用户名出现了 %d 次，应只写一次：%q", mentions, texts)
	}
	if !tt.HasText("👍") || !tt.HasText("😂") {
		t.Errorf("两种表情应合并显示在行内：%q", texts)
	}
	if tt.HasText("👍 1") {
		t.Errorf("只有一次表态时不该写数字：%q", texts)
	}
	if !tt.HasText("表态了你的帖子") {
		t.Errorf("表态消息缺少动词：%q", texts)
	}
}

// 多个人表态：名字用顿号连起来写在一处，超出上限的人用「等 N 人」概括，
// 仍然不套括号。
func TestNotificationReactionRowOthers(t *testing.T) {
	a := notificationWindowApp(t)
	st := a.tabs[notificationTabIndex()]
	st.items = []Item{{Key: "r2", Notif: &notification{
		ID: "r2", Type: "reaction",
		Payload: mustObject(t, `{"reactionType":"comment","postTitle":"一条帖子",
			"relations":[{"emoji":"👍","username":"a"},{"emoji":"👍","username":"b"},
				{"emoji":"👍","username":"c"},{"emoji":"👍","username":"d"}],
			"reactions":{"👍":4}}`),
	}}}

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	texts := tt.Texts()
	for _, want := range []string{"@a", "@b", "@c", "等 4 人"} {
		if !tt.HasText(want) {
			t.Errorf("表态行缺少 %q：%q", want, texts)
		}
	}
	if tt.HasText("@d") {
		t.Errorf("超出上限的人不该单独点名：%q", texts)
	}
	if !tt.HasText("👍 4") {
		t.Errorf("表情胶囊应带上次数：%q", texts)
	}
	for _, text := range texts {
		if strings.ContainsAny(text, "（）") {
			t.Errorf("表态不该套括号：%q", text)
		}
	}
}

// notificationWindowApp 造一份已登录、已加载一页消息的状态。窗口本身由
// 测试直接渲染 notificationsWindowView，headless 不创建真实窗口。
func notificationWindowApp(t *testing.T) *app {
	t.Helper()
	a := newApp(t.TempDir())
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer"}); err != nil {
		t.Fatal(err)
	}
	a.unread = 2
	st := a.tabs[notificationTabIndex()]
	st.loaded = true
	st.total = 2
	st.items = []Item{
		{Key: "n1", Notif: &notification{
			ID: "n1", Type: "mention",
			FromUser: mustObject(t, `{"username":"dannyng"}`),
			Payload:  mustObject(t, `{"commentText":"这条是提及"}`),
		}},
		{Key: "n2", Notif: &notification{ID: "n2", Type: "reply", IsRead: true}},
	}
	setNotificationSelected(st, "n1", true)
	return a
}

// 未登录时不发请求：点铃铛先弹全局授权窗，通知窗口本身不打开（通知需要
// read:me）。
func TestNotificationBellNeedsLogin(t *testing.T) {
	a := testApp(t)
	tt := ui.NewTester(a.view, 1100, 760)
	tt.Frame()
	if err := tt.Click("通知"); err != nil {
		t.Fatalf("点击铃铛失败：%v", err)
	}
	tt.Frame()
	if a.notifWin != nil {
		t.Error("未登录时不该打开通知窗口")
	}
	if !a.authGate.open {
		t.Error("未登录点铃铛应弹出授权弹窗")
	}
	if !tt.HasText("登录 2Libra 后才能查看「通知」。") {
		t.Errorf("授权弹窗没有说明原因：%q", tt.Texts())
	}
}

// 通知标题里只有 @昵称（连同头像、徽章）是资料卡的点击区；后面的「回复了 /
// 评论了」只是同一行的句子，不跟着点开资料卡。点句子仍然落到这条消息的目标。
func TestNotificationNameClickScopedToName(t *testing.T) {
	a := notificationWindowApp(t)
	st := a.tabs[notificationTabIndex()]
	st.loaded = true
	st.items = []Item{{Key: "r1", Notif: &notification{
		ID: "r1", Type: "reply", IsRead: true,
		FromUser: mustObject(t, `{"username":"alice"}`),
		Payload: mustObject(t, `{"postShortId":"wEOIDnn","postNodeSlug":"social",
			"postTitle":"社会观察","commentId":"c1","commentText":"说得对",
			"commentLevel":1}`),
	}}}

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	if err := tt.Click("@alice"); err != nil {
		t.Fatalf("点击 @昵称失败：%v（%q）", err, tt.Texts())
	}
	if a.userCard == nil || a.userCard.username != "alice" {
		t.Fatalf("点 @昵称 应打开 alice 的资料卡：%+v", a.userCard)
	}

	a.userCard = nil
	a.pageName = "list"
	a.detail = nil
	if err := tt.Click("回复了你的评论"); err != nil {
		t.Fatalf("点击动作文字失败：%v（%q）", err, tt.Texts())
	}
	if a.userCard != nil {
		t.Errorf("点「回复了」不该打开资料卡：%+v", a.userCard)
	}
	if a.pageName != "detail" {
		t.Errorf("点动作文字应落到这条消息的目标，实际页面 %q", a.pageName)
	}
}

// 点开一条帖子 / 评论类消息，主窗口切到该帖（带评论定位），通知窗口不关；
// 其它目标留在应用内（关注开资料卡，其余留在消息中心），不外跳浏览器。
func TestNotificationTargetOpensInMainWindow(t *testing.T) {
	a := notificationWindowApp(t)
	st := a.tabs[notificationTabIndex()]
	st.loaded = true
	st.items = []Item{{Key: "r1", Notif: &notification{
		ID: "r1", Type: "reply", CreatedAt: "2026-11-12T04:00:00Z",
		FromUser: mustObject(t, `{"username":"alice"}`),
		Payload: mustObject(t, `{"postShortId":"wEOIDnn","postNodeSlug":"social",
			"postTitle":"社会观察","commentId":"c1","commentText":"说得对",
			"commentLevel":1}`),
	}}}

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	a.notifShown = true // 模拟窗口正开着：点开消息不该把它收起来
	// 点卡片上不属于用户标识的部分：句首的头像与昵称现在是统一用户标识的
	// 点击区，点它会打开资料卡而不是这条消息的目标。
	if err := tt.Click("《社会观察》"); err != nil {
		t.Fatalf("点击消息行失败：%v", err)
	}
	if !a.notifShown {
		t.Error("点开帖子后通知窗口不该被关掉")
	}
	if a.pageName != "detail" {
		t.Fatalf("点开消息后主窗口应进入详情页，实际 %q", a.pageName)
	}
	if a.detail == nil || a.detail.shortID != "wEOIDnn" {
		t.Fatalf("主窗口没有打开这条消息的帖子：%+v", a.detail)
	}
	if a.detail.focusID != "c1" {
		t.Errorf("评论定位 = %q，期望 c1", a.detail.focusID)
	}

	// 关注消息指向站点用户页：在应用内打开那个人的资料卡，主窗口留在列表，
	// 也不交给系统浏览器（浏览器里可能是另一个账号）。
	a.pageName = "list"
	a.detail = nil
	a.userCard = nil
	st.items = []Item{{Key: "f1", Notif: &notification{
		ID: "f1", Type: "follow", IsRead: true,
		Payload: mustObject(t, `{"followerUsername":"bob"}`),
	}}}
	tt2 := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt2.Frame()
	// 同样避开句首的用户标识：点消息类型「关注」这一处。
	if err := tt2.Click("关注"); err != nil {
		t.Fatalf("点击消息行失败：%v", err)
	}
	if a.pageName != "list" {
		t.Errorf("站点链接不该把主窗口切走：%q", a.pageName)
	}
	if a.userCard == nil || a.userCard.username != "bob" {
		t.Errorf("关注消息没有在应用内打开 bob 的资料卡：%+v", a.userCard)
	}
	if urls := tt2.OpenedURLs(); len(urls) != 0 {
		t.Errorf("通知被交给了系统浏览器：%v", urls)
	}

	// 其它站点目标（RSS、投票、系统等）留在应用的消息中心里，不外跳浏览器。
	st.items = []Item{{Key: "s1", Notif: &notification{
		ID: "s1", Type: "system", IsRead: true,
		Payload: mustObject(t, `{"message":"订阅更新了","path":"/article/42"}`),
	}}}
	tt3 := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt3.Frame()
	if err := tt3.Click("订阅更新了"); err != nil {
		t.Fatalf("点击系统消息失败：%v", err)
	}
	if urls := tt3.OpenedURLs(); len(urls) != 0 {
		t.Errorf("系统消息被交给了系统浏览器：%v", urls)
	}
}

// 从通知跳到具体评论：默认把左侧正文收起，评论区占满整行，进来即见目标楼层。
// 同时确认不影响待已读记账，也不改变"目标没有评论定位"与"非通知跳转"的行为。
func TestNotificationCommentClickCollapsesBody(t *testing.T) {
	srv, _ := readRecorder(t)
	a, _ := notificationApp(t, srv)
	a.autoLoad = false

	// 通知 + 评论定位：收起正文，且待已读照常记账。
	a.openNotificationTarget(siteBaseURL+"/post/social/wEOIDnn?commentId=c1", "n1")
	if a.detail == nil || !a.detail.bodyCollapsed {
		t.Fatalf("从通知跳到评论应默认收起正文：%+v", a.detail)
	}
	if a.detail.notifID != "n1" || a.detail.notifCommentID != "c1" {
		t.Fatalf("收起正文破坏了待已读记账：%+v", a.detail)
	}

	// 通知 + 无评论定位（表态 / 收藏了帖子）：正文保持展开。
	a.openNotificationTarget(siteBaseURL+"/post/social/wEOIDnn", "n1")
	if a.detail == nil || a.detail.bodyCollapsed {
		t.Fatalf("通知跳到帖子正文不该收起：%+v", a.detail)
	}
	if a.detail.notifID != "" || a.detail.notifCommentID != "" {
		t.Fatalf("无评论定位不该记待已读：%+v", a.detail)
	}

	// 非通知路径（从列表按 CommentID 点进来）：正文仍展开。
	a.openDetail(Item{ShortID: "wEOIDnn", CommentID: "c1", URL: siteBaseURL + "/post/social/wEOIDnn"})
	if a.detail == nil || a.detail.bodyCollapsed {
		t.Fatalf("非通知跳转不该收起正文：%+v", a.detail)
	}
}

// 点开一条带评论定位的消息：评论还没出现在屏幕上时不标已读；那层楼真正
// 露出来之后自动提交一次按条已读。
func TestNotificationCommentClickMarksReadWhenVisible(t *testing.T) {
	srv, calls := readRecorder(t)
	a, st := notificationApp(t, srv)
	// autoLoad 关着：打开详情不拉正文与评论（由测试摆好），按条已读仍发往
	// 本地假服务。
	a.autoLoad = false
	a.openNotificationTarget(siteBaseURL+"/post/social/wEOIDnn?commentId=c1", "n1")
	if a.detail == nil || a.detail.notifID != "n1" || a.detail.notifCommentID != "c1" {
		t.Fatalf("点开消息没有记下待已读的评论：%+v", a.detail)
	}
	topic, _ := decodeTopic([]byte(detailTopicJSON), "wEOIDnn")
	a.detail.topic = &topic

	tt := ui.NewTester(a.view, 1100, 760)
	d := a.detail
	// 点开消息时评论还没到：待办先挂起；评论到位前的帧不该标已读。
	d.notifID, d.notifCommentID = "n1", "c1"
	d.replyList = nil
	d.replyTotal = 0
	tt.Frame()
	if d.notifID != "n1" {
		t.Fatalf("评论没到时不该落账：notifID=%q", d.notifID)
	}
	if got := calls(); len(got) != 0 {
		t.Fatalf("评论没到时不该发已读请求：%+v", got)
	}
	d.replyList = []replyItem{
		{ID: "c1", Author: "u", Floor: 1, Content: "被回复的那条"},
		{ID: "c2", Author: "u", Floor: 2, Content: "另一条评论"},
	}
	d.replyTotal = 2
	// 先把列表排好一帧，下一帧目标评论就在可视区里。
	tt.Frame()
	if f, l := d.list.Visible(); f > 0 || l < 0 || d.notifID != "" {
		t.Fatalf("评论到位后仍在可视区外：visible=%d..%d notifID=%q", f, l, d.notifID)
	}
	tt.Frame()
	waitReadCall(t, calls, `{"id":["n1"]}`)
	// 本地落账在请求结果回来之后：无头测试里它在请求协程里执行，等一拍。
	deadline := time.Now().Add(5 * time.Second)
	for !st.items[0].Notif.IsRead && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !st.items[0].Notif.IsRead {
		t.Error("自动已读没有落到本地消息行")
	}
	if d.notifID != "" || d.notifCommentID != "" {
		t.Error("看完后不该还挂着待已读的消息")
	}
	// 只落一次：后续帧不再重复提交。
	tt.Frame()
	tt.Frame()
	if got := calls(); len(got) != 1 || got[0].body != `{"id":["n1"]}` {
		t.Errorf("自动已读请求 = %+v", got)
	}
}

// waitReadCall 等本地假服务收到第一条已读请求再断言：请求本身在协程里发，
// 帧返回时它可能还没到。
func waitReadCall(t *testing.T, calls func() []readCall, body string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for len(calls()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	got := calls()
	if len(got) == 0 || got[0].body != body {
		t.Fatalf("已读请求 = %+v，期望 %s", got, body)
	}
}

// 目标评论不在首屏时先保持未读：用户没滚到那层楼就不算看过；滚进可视区
// 之后才落账。
func TestNotificationCommentReadWaitsUntilVisible(t *testing.T) {
	srv, calls := readRecorder(t)
	a, st := notificationApp(t, srv)
	a.autoLoad = false
	a.openNotificationTarget(siteBaseURL+"/post/social/wEOIDnn?commentId=c50", "n1")
	topic, _ := decodeTopic([]byte(detailTopicJSON), "wEOIDnn")
	a.detail.topic = &topic
	rows := make([]replyItem, 0, 60)
	for i := 0; i < 60; i++ {
		rows = append(rows, replyItem{
			ID: fmt.Sprintf("c%d", i), Author: "u", Floor: i + 1,
			Content: fmt.Sprintf("第%d条评论", i+1),
		})
	}
	a.detail.replyList = rows
	a.detail.replyTotal = len(rows)
	a.detail.replyLoaded = true

	tt := ui.NewTester(a.view, 1100, 760)
	// 这里 autoLoad 关着、评论由测试摆好：先确认没看到评论时没有落账。
	for i := 0; i < 3; i++ {
		tt.Frame()
	}
	if a.detail.notifID != "n1" || st.items[0].Notif.IsRead {
		t.Fatal("没看到目标评论就把消息标成了已读")
	}
	if got := calls(); len(got) != 0 {
		t.Fatalf("目标评论还没露出来就提交了已读：%+v", got)
	}

	// 滚到第 51 层：从下一帧起它在可视区里，消息这才落账。
	a.detail.list.ScrollTo(50, ui.Start)
	for i := 0; i < 3; i++ {
		tt.Frame()
	}
	if a.detail.notifID != "" {
		t.Error("目标评论进入可视区后仍挂着待已读消息")
	}
	waitReadCall(t, calls, `{"id":["n1"]}`)
	deadline := time.Now().Add(5 * time.Second)
	for !st.items[0].Notif.IsRead && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !st.items[0].Notif.IsRead {
		t.Error("自动已读没有落到本地消息行")
	}
}

// 系统通知 id 里的消息 id 用来按条已读；认不出前缀的 id 不做猜测。
func TestNoticeMessageID(t *testing.T) {
	cases := map[string]string{
		"t2-notification:n1":     "n1",
		"t2-notification:legacy": "legacy",
		"other-notification:n1":  "",
		"":                       "",
	}
	for id, want := range cases {
		if got := noticeMessageID(id); got != want {
			t.Errorf("noticeMessageID(%q) = %q，期望 %q", id, got, want)
		}
	}
}

// 窗口拉到最小尺寸时列表仍在窗口内滚动，标题栏按钮也还在。
func TestNotificationWindowFitsMinSize(t *testing.T) {
	a := notificationWindowApp(t)
	tt := ui.NewTester(a.notificationsWindowView, notifWindowMinWidth, notifWindowMinHeight)
	tt.Frame()
	closeR, ok := tt.Find("关闭")
	if !ok {
		t.Fatalf("小窗口里找不到关闭按钮：%q", tt.Texts())
	}
	if closeR.X < 0 || closeR.X+closeR.W > notifWindowMinWidth {
		t.Errorf("标题栏按钮超出窗口：%v", closeR)
	}
	row, ok := tt.Find("这条是提及")
	if !ok {
		t.Fatalf("小窗口里没有消息行：%q", tt.Texts())
	}
	if row.Y < 0 || row.Y+row.H > notifWindowMinHeight {
		t.Errorf("消息行超出窗口：%v", row)
	}
}

// 原生通知的点击回调只带 id：进程内能查到目标时在应用内打开，查不到时回到
// 消息中心（见 desktop.go 的 openNotice）。
func TestNotificationNoticeTarget(t *testing.T) {
	a := testApp(t)
	a.rememberNoticeTarget("t2-notification:n1", "https://2libra.com/post/ai-tools/ABC12345")
	if got := a.noticeTarget("t2-notification:n1"); got != "https://2libra.com/post/ai-tools/ABC12345" {
		t.Errorf("点击目标 = %q", got)
	}
	if got := a.noticeTarget("t2-notification:gone"); got != "" {
		t.Errorf("查不到目标时应为空串：%q", got)
	}
	// 映射有上限：超过容量后整体清空，不会无限增长。
	for i := 0; i < noticeTargetKeep+1; i++ {
		a.rememberNoticeTarget("t2-notification:bulk-"+strconv.Itoa(i), siteBaseURL+"/notifications")
	}
	if len(a.noticeTargets) > noticeTargetKeep {
		t.Errorf("映射未设上限：%d", len(a.noticeTargets))
	}
	if len(a.noticeTargets) == 0 {
		t.Error("清理后应保留最近写入的目标")
	}
}

/* ------------------------------------------------------------------
   通知快捷回复
----------------------------------------------------------------- */

// 快捷回复要按消息类型与 commentLevel 组装父评论与写层级：reply 的
// commentLevel 是被回复对象的层级，mention 的是被提及评论本身的层级。
func TestNotificationQuickReplyTarget(t *testing.T) {
	for _, tc := range []struct {
		name    string
		raw     string
		ok      bool
		shortID string
		target  replyTarget
	}{
		{
			name:    "回复帖子下的一级回复",
			raw:     `{"id":"n1","type":"reply","payload":{"postShortId":"abc12345","commentId":"c1","commentLevel":0}}`,
			ok:      true,
			shortID: "abc12345",
			target:  replyTarget{ID: "c1", Level: 1},
		},
		{
			name:    "回复你的评论",
			raw:     `{"id":"n1","type":"reply","payload":{"postShortId":"abc12345","commentId":"c1","commentLevel":1}}`,
			ok:      true,
			shortID: "abc12345",
			target:  replyTarget{ID: "c1", Level: 2},
		},
		{
			name: "三级评论缺父评论时不给快捷回复",
			raw:  `{"id":"n1","type":"reply","payload":{"postShortId":"abc12345","commentId":"c1","commentLevel":2}}`,
		},
		{
			name:    "三级评论带父评论",
			raw:     `{"id":"n1","type":"reply_mention","payload":{"postShortId":"abc12345","commentId":"c1","commentLevel":2,"parentCommentId":"p1"}}`,
			ok:      true,
			shortID: "abc12345",
			target:  replyTarget{ID: "c1", Level: 3, ParentID: "p1"},
		},
		{
			// 线上实测字段名：二级回复由对方新写的那条挂在我的一级评论下，
			// replyParentId 就是它的挂载点。
			name:    "二级评论带父评论（线上 replyParentId）",
			raw:     `{"id":"n1","type":"reply","payload":{"postShortId":"abc12345","commentId":"c1","commentLevel":2,"replyParentId":"p1"}}`,
			ok:      true,
			shortID: "abc12345",
			target:  replyTarget{ID: "c1", Level: 3, ParentID: "p1"},
		},
		{
			// 三级回复并提及：对方那条已经是三级评论，父在 replyParentId 里。
			// 之前只认 parentCommentId / parentId，导致入口被无条件关掉。
			name:    "三级回复带父评论（线上 replyParentId）",
			raw:     `{"id":"n1","type":"reply_mention","payload":{"postShortId":"abc12345","commentId":"c1","commentLevel":3,"replyParentId":"p1"}}`,
			ok:      true,
			shortID: "abc12345",
			target:  replyTarget{ID: "c1", Level: 3, ParentID: "p1"},
		},
		{
			name: "三级回复缺父评论时仍不给快捷回复",
			raw:  `{"id":"n1","type":"reply_mention","payload":{"postShortId":"abc12345","commentId":"c1","commentLevel":3}}`,
		},
		{
			name:    "回复附言时发顶层评论",
			raw:     `{"id":"n1","type":"reply","payload":{"postShortId":"abc12345","target":"postscript"}}`,
			ok:      true,
			shortID: "abc12345",
		},
		{
			name:    "帖子里提及",
			raw:     `{"id":"n1","type":"mention","payload":{"postShortId":"abc12345","commentLevel":0}}`,
			ok:      true,
			shortID: "abc12345",
		},
		{
			name:    "评论里提及",
			raw:     `{"id":"n1","type":"mention","payload":{"postShortId":"abc12345","commentId":"c2","commentLevel":2}}`,
			ok:      true,
			shortID: "abc12345",
			target:  replyTarget{ID: "c2", Level: 2},
		},
		{
			name:    "path 里带帖子定位",
			raw:     `{"id":"n1","type":"mention","payload":{"path":"/post/social/ABC12345?commentId=c3","commentId":"c3","commentLevel":1}}`,
			ok:      true,
			shortID: "ABC12345",
			target:  replyTarget{ID: "c3", Level: 1},
		},
		{
			name: "表态不可回复",
			raw:  `{"id":"n1","type":"reaction","payload":{"postShortId":"abc12345","commentId":"c1","commentLevel":1}}`,
		},
		{
			// 打赏挂在评论上却没有可回复的正文：不能凭空造一条评论。
			name: "打赏不可回复",
			raw:  `{"id":"n1","type":"get_reward","payload":{"postShortId":"abc12345","commentId":"c1","commentLevel":1,"amount":500}}`,
		},
		{
			name: "关注不可回复",
			raw:  `{"id":"n1","type":"follow","payload":{"postShortId":"abc12345","followerUsername":"way"}}`,
		},
		{
			name: "缺帖子定位",
			raw:  `{"id":"n1","type":"reply","payload":{"commentId":"c1","commentLevel":1}}`,
		},
		{
			name: "说是评论回复但缺评论 id",
			raw:  `{"id":"n1","type":"reply","payload":{"postShortId":"abc12345","commentLevel":1}}`,
		},
		{
			name: "说是评论提及但缺评论 id",
			raw:  `{"id":"n1","type":"mention","payload":{"postShortId":"abc12345","commentLevel":2}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := decodeNotificationObject(mustObject(t, tc.raw))
			if n == nil {
				t.Fatal("消息解码失败")
			}
			v := notificationViewOf(n)
			if v.CanReply != tc.ok {
				t.Fatalf("CanReply = %v，期望 %v", v.CanReply, tc.ok)
			}
			if !tc.ok {
				return
			}
			if v.ReplyShortID != tc.shortID || v.ReplyTarget != tc.target {
				t.Errorf("快捷回复目标 = %q / %+v，期望 %q / %+v",
					v.ReplyShortID, v.ReplyTarget, tc.shortID, tc.target)
			}
		})
	}
}

// 三级评论确实没有父 id 时才降级：不给快捷回复入口，但点开消息仍要定位到
// 那条评论，让用户一步落到正确楼层手动回复。这里用线上 payload 的形状。
func TestNotificationQuickReplyWithoutParentStillLocates(t *testing.T) {
	n := decodeNotificationObject(mustObject(t, `{
		"id":"n1","type":"reply_mention","related_id":"c3",
		"payload":{
			"postId":"7d6e534b-24d2-47cf-8540-84e5a977d46d",
			"postSlug":"不懂就问","commentId":"c3","flatFloor":8,
			"postTitle":"不懂就问","commentText":"@me 哦哦","postShortId":"_b5WcHx",
			"commentLevel":3,"locatedFloor":3,
			"postNodeName":"发药","postNodeSlug":"PT"
		}
	}`))
	if n == nil {
		t.Fatal("消息解码失败")
	}
	v := notificationViewOf(n)
	if v.CanReply {
		t.Errorf("缺父评论时应关掉快捷回复：%+v", v.ReplyTarget)
	}
	if !strings.Contains(v.TargetURL, "commentId=c3") {
		t.Errorf("点开目标没有带上评论定位：%q", v.TargetURL)
	}

	a := testApp(t)
	a.openNotificationTarget(v.TargetURL, n.ID)
	if a.detail == nil {
		t.Fatal("点开消息没有进入详情")
	}
	d := a.detail
	if d.shortID != "_b5WcHx" {
		t.Errorf("打开的帖子不对：%q", d.shortID)
	}
	if d.focusID != "c3" || !d.focusPending || !d.flat {
		t.Errorf("没有定位到目标评论：focusID=%q pending=%v flat=%v",
			d.focusID, d.focusPending, d.flat)
	}
}

// 快捷回复的完整链路：在消息卡片里展开输入框、打字、发送，请求必须带
// replyCommentId 与显式 level；成功后收起输入框、清空草稿并提示结果。
func TestNotificationQuickReplyPostsComment(t *testing.T) {
	var mu sync.Mutex
	var path, body, key string
	posted := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/replies"):
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			path, body, key = r.URL.Path, string(b), r.Header.Get("Idempotency-Key")
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprint(w, envelopeJSON(`{"id":"r1","content":"收到","author":{"username":"jimmy"}}`))
			posted <- struct{}{}
		case strings.HasSuffix(r.URL.Path, "/notifications/read"):
			_, _ = fmt.Fprint(w, envelopeJSON(`{"ok":true}`))
		default:
			t.Errorf("快捷回复发出了意外请求：%s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	a := newApp(t.TempDir())
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer"}); err != nil {
		t.Fatal(err)
	}
	a.autoLoad = true
	a.client = &Client{HTTP: srv.Client(), Base: srv.URL + "/api", Auth: a.auth}
	a.unreadLoading = true
	st := a.tabs[notificationTabIndex()]
	st.loaded = true
	st.total, st.totalPages, st.page = 1, 1, 1
	st.items = []Item{{Key: "n1", Notif: &notification{
		ID: "n1", Type: "reply", IsRead: false,
		FromUser: mustObject(t, `{"username":"alice"}`),
		Payload: mustObject(t, `{"postShortId":"abc12345","commentId":"c1",
			"commentLevel":1,"commentText":"说得对","postTitle":"一条帖子"}`),
	}}}

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	a.pageName = "list"
	if err := tt.Click("快捷回复"); err != nil {
		t.Fatalf("找不到快捷回复入口：%v（%q）", err, tt.Texts())
	}
	tt.Frame()
	if a.pageName != "list" {
		t.Errorf("点快捷回复不该打开帖子：%q", a.pageName)
	}
	if !tt.HasText("快捷回复内容") {
		t.Fatalf("快捷回复输入框没有展开：%q", tt.Texts())
	}
	if err := tt.Click("快捷回复内容"); err != nil {
		t.Fatalf("点输入框失败：%v", err)
	}
	tt.Type("收到")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("点发送失败：%v（%q）", err, tt.Texts())
	}

	select {
	case <-posted:
	case <-time.After(5 * time.Second):
		t.Fatal("快捷回复请求超时")
	}
	waitFor(t, func() bool { return !st.quickReplyPosting }, "快捷回复没有收尾")

	mu.Lock()
	gotPath, gotBody, gotKey := path, body, key
	mu.Unlock()
	if gotPath != "/api/v1/topics/abc12345/replies" {
		t.Errorf("发评论路径 = %q", gotPath)
	}
	if gotKey == "" {
		t.Error("快捷回复缺少 Idempotency-Key")
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(gotBody), &sent); err != nil {
		t.Fatalf("请求体不是 JSON：%s", gotBody)
	}
	if sent["content"] != "收到" || sent["replyCommentId"] != "c1" ||
		sent["parentId"] != "c1" || sent["level"] != float64(2) {
		t.Errorf("快捷回复请求体不对：%s", gotBody)
	}
	if st.quickReplyOpen != "" || st.quickReplyDraft != "" {
		t.Errorf("发送成功后没有收起输入框：open=%q draft=%q", st.quickReplyOpen, st.quickReplyDraft)
	}
	waitFor(t, func() bool { return st.items[0].Notif.IsRead }, "回复成功后没有把消息标为已读")
	// 结果提示排在标已读之后：等它出现在窗口上。
	waitForShownToast(t, a, tt, "已回复 @alice")
}

// 发送失败时保留草稿与输入框：用户不必重新打一遍。
func TestNotificationQuickReplyKeepsDraftOnFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = fmt.Fprint(w, `{"c":500,"code":"server_error","m":"服务端错误","d":null}`)
	}))
	defer srv.Close()

	a := newApp(t.TempDir())
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer"}); err != nil {
		t.Fatal(err)
	}
	a.autoLoad = true
	a.client = &Client{HTTP: srv.Client(), Base: srv.URL + "/api", Auth: a.auth}
	a.unreadLoading = true
	st := a.tabs[notificationTabIndex()]
	st.loaded = true
	st.total, st.totalPages, st.page = 1, 1, 1
	st.items = []Item{{Key: "n1", Notif: &notification{
		ID: "n1", Type: "reply", IsRead: false,
		FromUser: mustObject(t, `{"username":"alice"}`),
		Payload:  mustObject(t, `{"postShortId":"abc12345","commentId":"c1","commentLevel":1}`),
	}}}

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	if err := tt.Click("快捷回复"); err != nil {
		t.Fatalf("找不到快捷回复入口：%v（%q）", err, tt.Texts())
	}
	tt.Frame()
	if err := tt.Click("快捷回复内容"); err != nil {
		t.Fatalf("点输入框失败：%v", err)
	}
	tt.Type("没发出去的回复")
	tt.Frame()
	if err := tt.Click("发送"); err != nil {
		t.Fatalf("点发送失败：%v（%q）", err, tt.Texts())
	}
	waitFor(t, func() bool { return !st.quickReplyPosting }, "快捷回复没有收尾")

	if st.quickReplyOpen != "n1" || st.quickReplyDraft != "没发出去的回复" {
		t.Errorf("失败后草稿/输入框没有保留：open=%q draft=%q",
			st.quickReplyOpen, st.quickReplyDraft)
	}
	// 失败原因排在收尾标志之后：等它被这一帧领走画到窗口上。
	waitForShownToast(t, a, tt, "回复失败")
}

// 只有未读消息才提供快捷回复：已读消息已经看过，卡片头不再出现入口。
func TestNotificationQuickReplyOnlyForUnread(t *testing.T) {
	a := newApp(t.TempDir())
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer"}); err != nil {
		t.Fatal(err)
	}
	a.unreadLoading = true
	st := a.tabs[notificationTabIndex()]
	st.loaded = true
	st.total, st.totalPages, st.page = 1, 1, 1
	st.items = []Item{{Key: "n1", Notif: &notification{
		ID: "n1", Type: "reply", IsRead: true,
		FromUser: mustObject(t, `{"username":"alice"}`),
		Payload:  mustObject(t, `{"postShortId":"abc12345","commentId":"c1","commentLevel":1}`),
	}}}

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	if tt.HasText("快捷回复") {
		t.Fatalf("已读消息不该提供快捷回复：%q", tt.Texts())
	}

	st.items[0].Notif.IsRead = false
	tt.Frame()
	if !tt.HasText("快捷回复") {
		t.Errorf("未读消息应提供快捷回复：%q", tt.Texts())
	}
}
