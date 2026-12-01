package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"
)

// 一条别人回复我的消息：作者 uuid 在 from_user，帖子与评论定位在 payload。
// commentLevel=0 表示被回复的是帖子，写层级为 1，不需要父评论。
const notifInteractReply = `{"id":"n1","type":"reply",
  "from_user":{"id":"u2","username":"danny","avatar_url":null},
  "payload":{"postShortId":"AB12","postNodeSlug":"work","postTitle":"标题",
    "commentId":"c1","commentText":"说得对","commentLevel":0}}`

const notifInteractReplies = `{"items":[{"id":"c1","content":"说得对","floor":2,
  "flat_floor":7,"author":{"id":"u2","username":"danny"}}],
  "total":1,"page":1,"limit":30,"total_pages":1}`

// notifInteractServer 把通知里按需读详情、表态 / 打赏的写请求都接在同一台
// 测试服务器上，并记录写请求的目标、请求体与幂等键。
type notifInteractServer struct {
	mu      sync.Mutex
	paths   []string
	bodies  []map[string]any
	keys    []string
	onWrite func(string)
}

func (s *notifInteractServer) handler(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer test-token" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/v1/topics/AB12":
		io.WriteString(w, envelopeJSON(interactJSON))
	case r.Method == http.MethodGet && r.URL.Path == "/v1/topics/AB12/replies":
		io.WriteString(w, envelopeJSON(notifInteractReplies))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/reaction"),
		r.Method == http.MethodPost && r.URL.Path == "/v1/rewards":
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.paths = append(s.paths, r.Method+" "+r.URL.Path)
		s.bodies = append(s.bodies, body)
		s.keys = append(s.keys, r.Header.Get("Idempotency-Key"))
		s.mu.Unlock()
		if s.onWrite != nil {
			s.onWrite(r.URL.Path)
		}
		io.WriteString(w, envelopeJSON(`{}`))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (s *notifInteractServer) last() (string, map[string]any, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.paths) == 0 {
		return "", nil, ""
	}
	i := len(s.paths) - 1
	return s.paths[i], s.bodies[i], s.keys[i]
}

func newNotifInteractServer(t *testing.T) (*notifInteractServer, *httptest.Server) {
	t.Helper()
	s := &notifInteractServer{}
	srv := httptest.NewServer(http.HandlerFunc(s.handler))
	t.Cleanup(srv.Close)
	return s, srv
}

// notifInteractTestApp 造一份已登录、列表里只有一条消息的通知窗口状态。
// 窗口由测试直接渲染 notificationsWindowView，headless 不创建真实窗口。
func notifInteractTestApp(t *testing.T, srv *httptest.Server, raw string) (*app, *tabState) {
	t.Helper()
	a := loginApp(t, srv)
	st := a.tabs[notificationTabIndex()]
	st.loaded = true
	st.noMore = true // 别让列表在首帧自动续拉到测试服务器的 404
	n := decodeNotification([]byte(raw))
	if n == nil {
		t.Fatal("测试消息解析失败")
	}
	st.items = []Item{{Key: n.ID, Notif: n}}
	return a, st
}

func waitNotifReady(t *testing.T, st *tabState) {
	t.Helper()
	waitFor(t, func() bool { return st.notifInteract.ready }, "通知表态数据没有读好")
}

// 入口只出现在「别人写的内容」上：系统消息没有帖子定位，自己写的回复不该
// 出现会通知对方的入口。
func TestNotificationInteractEntryVisibility(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()

	a, _ := notifInteractTestApp(t, srv, notifInteractReply)
	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	for _, label := range []string{"快速表态", "快速打赏"} {
		if _, ok := tt.Find(label); !ok {
			t.Errorf("别人的回复应有「%s」入口：%q", label, tt.Texts())
		}
	}

	system, _ := notifInteractTestApp(t, srv,
		`{"id":"n2","type":"system","payload":{"title":"活动"}}`)
	tt2 := ui.NewTester(system.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt2.Frame()
	for _, label := range []string{"快速表态", "快速打赏"} {
		if _, ok := tt2.Find(label); ok {
			t.Errorf("系统消息不该有「%s」入口：%q", label, tt2.Texts())
		}
	}

	own, _ := notifInteractTestApp(t, srv,
		strings.Replace(notifInteractReply, `"username":"danny"`, `"username":"reader"`, 1))
	tt3 := ui.NewTester(own.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt3.Frame()
	for _, label := range []string{"快速表态", "快速打赏"} {
		if _, ok := tt3.Find(label); ok {
			t.Errorf("自己的内容不该有「%s」入口：%q", label, tt3.Texts())
		}
	}
}

// 未登录点入口只走授权弹窗，不打开气泡、不发请求。
func TestNotificationInteractRequiresLogin(t *testing.T) {
	s, srv := newNotifInteractServer(t)
	a, st := notifInteractTestApp(t, srv, notifInteractReply)
	if err := a.auth.clearToken(); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	if err := tt.Click("快速表态"); err != nil {
		t.Fatalf("点击表态入口失败：%v（%q）", err, tt.Texts())
	}
	if !a.authGate.open {
		t.Fatal("未登录点表态应弹授权窗")
	}
	if st.notifInteract.open || st.notifInteract.id != "" {
		t.Errorf("未登录不该打开气泡：%+v", st.notifInteract)
	}
	s.mu.Lock()
	calls := len(s.paths)
	s.mu.Unlock()
	if calls != 0 {
		t.Errorf("未登录不该发请求，实际 %d 次", calls)
	}
}

// 行内表态：按需读帖子与评论后，评论表态请求体里的作者 uuid、节点 uuid、
// 路径、正文与楼层都要和文档一致；成功提示写回通知窗口。
func TestNotificationQuickReaction(t *testing.T) {
	s, srv := newNotifInteractServer(t)
	a, st := notifInteractTestApp(t, srv, notifInteractReply)
	done := make(chan error, 2)
	a.onInteractDone = func(err error) { done <- err }

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	if err := tt.Click("快速表态"); err != nil {
		t.Fatalf("点击表态入口失败：%v（%q）", err, tt.Texts())
	}
	if a.pageName == "detail" {
		t.Error("点行内表态不该顺带打开帖子详情")
	}
	waitNotifReady(t, st)
	tt.Frame()
	if err := tt.Click("选择表情 ❤️"); err != nil {
		t.Fatalf("点击表情失败：%v（%q）", err, tt.Texts())
	}
	if err := waitInteract(t, done); err != nil {
		t.Fatalf("通知表态失败：%v", err)
	}
	path, body, key := s.last()
	if path != "POST /v1/replies/c1/reaction" {
		t.Errorf("表态请求 = %q，期望 POST /v1/replies/c1/reaction", path)
	}
	want := map[string]any{
		"emoji": "❤️", "recUserId": "u2", "path": "/post/work/AB12",
		"comment": "说得对", "locatedFloor": float64(2), "flatFloor": float64(7), "nodeId": "node-1",
	}
	for k, v := range want {
		if body[k] != v {
			t.Errorf("表态请求体 %s = %v，期望 %v（%v）", k, body[k], v, body)
		}
	}
	if key != "" {
		t.Errorf("表态端点不该带幂等键：%q", key)
	}
	waitForShownToast(t, a, tt, "已添加表情 ❤️")
}

// 同样的消息在打赏入口里只发 POST /v1/rewards，必须带幂等键；金额取气泡里
// 选中的常用金额，目标是评论而不是帖子。
func TestNotificationQuickReward(t *testing.T) {
	s, srv := newNotifInteractServer(t)
	a, st := notifInteractTestApp(t, srv, notifInteractReply)
	done := make(chan error, 2)
	a.onInteractDone = func(err error) { done <- err }

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	if err := tt.Click("快速打赏"); err != nil {
		t.Fatalf("点击打赏入口失败：%v（%q）", err, tt.Texts())
	}
	waitNotifReady(t, st)
	tt.Frame()
	if err := tt.Click("常用金额 200 金币"); err != nil {
		t.Fatalf("点常用金额失败：%v（%q）", err, tt.Texts())
	}
	if err := tt.Click("打赏 200 金币"); err != nil {
		t.Fatalf("点确认打赏失败：%v（%q）", err, tt.Texts())
	}
	if err := waitInteract(t, done); err != nil {
		t.Fatalf("通知打赏失败：%v", err)
	}
	path, body, key := s.last()
	if path != "POST /v1/rewards" {
		t.Errorf("打赏请求 = %q，期望 POST /v1/rewards", path)
	}
	if body["type"] != "comment" || body["comment_id"] != "c1" || body["amount"] != float64(200) {
		t.Errorf("打赏请求体不对：%v", body)
	}
	if !keyPattern.MatchString(key) {
		t.Errorf("打赏缺少合法幂等键：%q", key)
	}
	waitForShownToast(t, a, tt, "已打赏 200 金币")
}

// 气泡里常驻关闭按钮：点它只收起气泡，不打开帖子，也不改结果状态。
func TestNotificationInteractCloseButton(t *testing.T) {
	_, srv := newNotifInteractServer(t)
	a, st := notifInteractTestApp(t, srv, notifInteractReply)

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	if err := tt.Click("快速表态"); err != nil {
		t.Fatalf("点击表态入口失败：%v（%q）", err, tt.Texts())
	}
	waitNotifReady(t, st)
	tt.Frame()
	if err := tt.Click("关闭气泡"); err != nil {
		t.Fatalf("点击关闭按钮失败：%v（%q）", err, tt.Texts())
	}
	if st.notifInteract.open {
		t.Error("点关闭后气泡仍处于打开状态")
	}
	tt.Frame()
	if _, ok := tt.Find("选择表情 ❤️"); ok {
		t.Errorf("气泡收起后不该还有表情按钮：%q", tt.Texts())
	}
}

// 评论在评论列表第一页里找不到时，仍可用 payload 的 from_user uuid 与楼层
// 组装请求，不会因为一次读评论失败就把入口变成死路。
func TestNotificationInteractFallsBackToPayload(t *testing.T) {
	s, srv := newNotifInteractServer(t)
	a, st := notifInteractTestApp(t, srv, notifInteractReply)
	// 先塞一份命中缓存，避免走网络；缓存里没有评论，作者 uuid 来自 payload。
	target, ok := notificationInteractBase(st.items[0].Notif)
	if !ok {
		t.Fatal("payload 解析失败")
	}
	topic, err := decodeTopic([]byte(interactJSON), "AB12")
	if err != nil {
		t.Fatal(err)
	}
	a.notifInteractCache = map[string]notifInteractCached{
		target.ShortID: {Topic: topic},
	}
	if err := a.auth.storeToken(tokenData{AccessToken: "test-token", TokenType: "Bearer", Username: "reader"}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	a.onInteractDone = func(err error) { done <- err }

	tt := ui.NewTester(a.notificationsWindowView, notifWindowWidth, notifWindowHeight)
	tt.Frame()
	if err := tt.Click("快速表态"); err != nil {
		t.Fatalf("点击表态入口失败：%v", err)
	}
	// 从缓存读取是同步的，点完就已经就绪。
	if !st.notifInteract.ready {
		t.Fatal("命中缓存应立刻就绪")
	}
	tt.Frame()
	if err := tt.Click("选择表情 🎉"); err != nil {
		t.Fatalf("点击表情失败：%v（%q）", err, tt.Texts())
	}
	if err := waitInteract(t, done); err != nil {
		t.Fatalf("表态失败：%v", err)
	}
	_, body, _ := s.last()
	if body["recUserId"] != "u2" || body["locatedFloor"] != float64(0) {
		t.Errorf("读不到评论时应退回 payload 字段：%v", body)
	}
}
