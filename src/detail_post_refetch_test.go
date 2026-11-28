package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// postRefetchApp 造一个已登录、开启自动加载的详情页，评论接口指向测试服务器。
// 发表后的重拉依赖 autoLoad，因此这里显式打开；openDetail 自身的请求由 handler
// 用 POST / GET 分流处理。
func postRefetchApp(t *testing.T, srv *httptest.Server) *app {
	t.Helper()
	a := testApp(t)
	a.autoLoad = true
	// 无头测试的 publish 在请求协程里跑，关掉详情缓存避免测试返回后仍写盘，
	// 与 t.TempDir 的清理竞态。
	a.kv = nil
	a.client = &Client{HTTP: srv.Client(), Base: srv.URL + "/api"}
	m := newAuthManager(t.TempDir())
	m.apiBase = srv.URL + "/api"
	m.http = srv.Client()
	_ = m.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer", Username: "jimmy"})
	a.auth = m
	a.client.Auth = m
	a.openDetail(Item{ShortID: "JBYGf2A", URL: "https://2libra.com/post/work/JBYGf2A"})
	topic, _ := decodeTopic([]byte(detailTopicJSON), "JBYGf2A")
	a.detail.topic = &topic
	return a
}

// postRefetchServe 按方法分流：POST 回创建结果，GET 回评论列表。page1Body 是
// 重拉第一页的内容；返回的函数读出累计的请求方法，便于断言重拉确实发生。
func postRefetchServe(t *testing.T, page1Body string) (*httptest.Server, func() int) {
	t.Helper()
	var mu sync.Mutex
	getCount := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/oauth/token" {
			_, _ = fmt.Fprint(w, `{"c":0,"d":{"access_token":"tok","refresh_token":"r","token_type":"Bearer","expires_in":3600}}`)
			return
		}
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprint(w, envelopeJSON(`{"id":"new1","content":"新评论权威正文","floor":99,"author":{"username":"jimmy"},"created_at":"2026-11-28T10:00:00.000Z"}`))
			return
		}
		mu.Lock()
		getCount++
		mu.Unlock()
		if r.URL.Query().Get("page") != "1" {
			_, _ = fmt.Fprint(w, envelopeJSON(`{"items":[],"total":1,"page":2,"limit":100,"total_pages":1}`))
			return
		}
		_, _ = fmt.Fprint(w, envelopeJSON(page1Body))
	}))
	return srv, func() int { mu.Lock(); defer mu.Unlock(); return getCount }
}

// 发表成功后要重新获取回复：GET 评论接口应比发表前多一次，且列表用服务端
// 回来的权威版本（正文、楼层、作者），视口仍定位到刚发的那条，不误显示
// 「来自评论定位」。
func TestReplyPostedRefetchesReplies(t *testing.T) {
	page1 := `{"items":[
		{"id":"c1","content":"第一楼","floor":1,"created_at":"2026-11-01T10:00:00.000Z","author":{"username":"dannyng"}},
		{"id":"new1","content":"服务端改正后的正文","floor":9,"created_at":"2026-11-28T10:00:00.000Z","author":{"username":"jimmy"}}
	],"total":2,"page":1,"limit":100,"total_pages":1}`
	srv, getCount := postRefetchServe(t, page1)
	defer srv.Close()

	a := postRefetchApp(t, srv)
	pg := decodeReplies([]byte(detailRepliesJSON))
	a.detail.replyList = flattenReplies(pg)
	a.detail.replyTotal = pg.Total
	a.detail.replyLoaded = true
	a.detail.replyNoMore = true
	a.detail.draft = "刚发的评论"

	before := getCount()
	tt := ui.NewTester(a.view, 1100, 760)
	posted := make(chan struct{})
	a.onReplyPosted = func(replyItem, error) { close(posted) }
	a.submitReply()
	select {
	case <-posted:
	case <-time.After(3 * time.Second):
		t.Fatal("发送回调超时")
	}

	deadline := time.Now().Add(3 * time.Second)
	for getCount() <= before {
		if time.Now().After(deadline) {
			t.Fatalf("发表后没有重新获取回复：GET 次数仍为 %d", getCount())
		}
		time.Sleep(5 * time.Millisecond)
	}
	// 等重拉回调落地：列表出现服务端正文、待定位状态被消费。
	for {
		at := replyIndexByID(a.detail.replyList, "new1")
		if at >= 0 && a.detail.replyList[at].Content == "服务端改正后的正文" && a.detail.postLocate.id == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("重拉结果未落地：列表=%+v postLocate=%+v",
				a.detail.replyList, a.detail.postLocate)
		}
		time.Sleep(5 * time.Millisecond)
	}

	tt.Frame()
	if !tt.HasText("服务端改正后的正文") {
		t.Errorf("重拉后的权威正文没有渲染：%q", tt.Texts())
	}
	if a.detail.replyTotal != 2 {
		t.Errorf("评论总数没有用服务端值：%d", a.detail.replyTotal)
	}
	if tt.HasText("来自评论定位") {
		t.Errorf("自己发表后的重拉不该显示「来自评论定位」：%q", tt.Texts())
	}
	if first, last := a.detail.list.Visible(); last < first || last < 0 {
		t.Errorf("重拉后评论列表没有可见行：first=%d last=%d", first, last)
	}
}

// 服务端短暂没同步刚发的评论时，重拉的整页替换不能把这条冲掉：用本地副本
// 补回，总数沿用发表后的值，视口仍定位到它。
func TestReplyRefetchKeepsUnsyncedComment(t *testing.T) {
	page1 := `{"items":[
		{"id":"c1","content":"第一楼","floor":1,"created_at":"2026-11-01T10:00:00.000Z","author":{"username":"dannyng"}}
	],"total":4,"page":1,"limit":100,"total_pages":1}`
	srv, getCount := postRefetchServe(t, page1)
	defer srv.Close()

	a := postRefetchApp(t, srv)
	pg := decodeReplies([]byte(detailRepliesJSON))
	a.detail.replyList = flattenReplies(pg)
	a.detail.replyTotal = pg.Total
	a.detail.replyLoaded = true
	a.detail.replyNoMore = true
	a.detail.draft = "刚发的评论"

	before := getCount()
	posted := make(chan struct{})
	a.onReplyPosted = func(replyItem, error) { close(posted) }
	a.submitReply()
	select {
	case <-posted:
	case <-time.After(3 * time.Second):
		t.Fatal("发送回调超时")
	}

	deadline := time.Now().Add(3 * time.Second)
	for getCount() <= before || a.detail.postLocate.id != "" {
		if time.Now().After(deadline) {
			t.Fatalf("重拉未落地：GET=%d postLocate=%+v", getCount(), a.detail.postLocate)
		}
		time.Sleep(5 * time.Millisecond)
	}
	at := replyIndexByID(a.detail.replyList, "new1")
	if at < 0 {
		t.Fatalf("服务端没同步时本地评论被冲掉：%+v", a.detail.replyList)
	}
	if got := a.detail.replyList[at].Content; got != "新评论权威正文" {
		t.Errorf("本地保底评论正文不对：%q", got)
	}
	// 服务端 total=4 没算上 new1，发表后是 5；取较大者别倒退。
	if a.detail.replyTotal != 5 {
		t.Errorf("本地保底后总数倒退：%d，期望 5", a.detail.replyTotal)
	}
}

// 发表时已有在途拉取：重拉会被 replyLoading 挡回。等旧请求落地后要补一次
// 真正的重拉，且新评论不能被旧结果冲掉。
func TestReplyRefetchQueuedBehindInFlightLoad(t *testing.T) {
	release := make(chan struct{})
	var mu sync.Mutex
	getCount := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/oauth/token" {
			_, _ = fmt.Fprint(w, `{"c":0,"d":{"access_token":"tok","refresh_token":"r","token_type":"Bearer","expires_in":3600}}`)
			return
		}
		if r.Method == http.MethodPost {
			w.WriteHeader(http.StatusCreated)
			_, _ = fmt.Fprint(w, envelopeJSON(`{"id":"new1","content":"新评论权威正文","floor":99,"author":{"username":"jimmy"},"created_at":"2026-11-28T10:00:00.000Z"}`))
			return
		}
		mu.Lock()
		getCount++
		mu.Unlock()
		if r.URL.Query().Get("page") == "2" {
			<-release // 模拟滚动续拉的在途慢请求
		}
		_, _ = fmt.Fprint(w, envelopeJSON(`{"items":[
			{"id":"c1","content":"第一楼","floor":1,"created_at":"2026-11-01T10:00:00.000Z","author":{"username":"dannyng"}}
		],"total":4,"page":1,"limit":100,"total_pages":1}`))
	}))
	defer srv.Close()

	a := postRefetchApp(t, srv)
	pg := decodeReplies([]byte(detailRepliesJSON))
	a.detail.replyList = flattenReplies(pg)
	a.detail.replyTotal = pg.Total
	a.detail.replyLoaded = true
	a.detail.draft = "刚发的评论"

	// 等 openDetail 的自动加载彻底结束，再取令牌制造在途请求。
	deadline := time.Now().Add(3 * time.Second)
	for a.detail.replyLoading {
		if time.Now().After(deadline) {
			t.Fatal("首屏自动加载没有结束")
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	before := getCount
	mu.Unlock()

	// 先在途拉第二页（模拟滚动续拉），制造 replyLoading 窗口；这个请求被
	// handler 卡住，直到 release 才落地。
	a.detail.replyPage = 2
	a.loadReplies(2)
	deadline = time.Now().Add(3 * time.Second)
	for !a.detail.replyLoading {
		if time.Now().After(deadline) {
			t.Fatal("在途请求没有开始")
		}
		time.Sleep(5 * time.Millisecond)
	}

	posted := make(chan struct{})
	a.onReplyPosted = func(replyItem, error) { close(posted) }
	a.submitReply()
	select {
	case <-posted:
	case <-time.After(3 * time.Second):
		t.Fatal("发送回调超时")
	}
	if !a.detail.postLocate.queued {
		t.Fatal("发表时有在途请求，重拉应排队")
	}

	close(release)
	// 在途落地后应自动补拉一次：GET 比发表前多 2 次（在途 + 补拉），
	// postLocate 最终被消费。
	deadline = time.Now().Add(3 * time.Second)
	for {
		mu.Lock()
		gets := getCount
		mu.Unlock()
		if gets >= before+2 && a.detail.postLocate.id == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("排队重拉没有发生：GET=%d（基准 %d）postLocate=%+v", gets, before, a.detail.postLocate)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if replyIndexByID(a.detail.replyList, "new1") < 0 {
		t.Errorf("排队重拉后新评论不在列表：%+v", a.detail.replyList)
	}
}
