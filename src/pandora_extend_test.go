package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// 延期的数据层与界面：只读报价的字段与 reason、查询/扣费的请求契约、
// 实际扣费以响应为准、未开通降级、窄卡片可操作与代理出口。

func TestDecodePandoraExtendCost(t *testing.T) {
	q := decodePandoraExtendQuote(json.RawMessage(`{
		"box_instance_id":"b1","extend_cost":300,"can_extend":true,"reason":null,
		"expire_at":"2026-11-12T12:00:00.000Z","new_expire_at":"2026-11-13T12:00:00.000Z",
		"unknown_field":"ignored"}`))
	if !q.Known || !q.CanExtend || !q.CostKnown || q.Cost != 300 || q.InstanceID != "b1" {
		t.Fatalf("可延期的报价解码不对：%+v", q)
	}
	if q.NewExpireAt == "" || q.Reason != "" {
		t.Errorf("有效期 / reason 解码不对：%+v", q)
	}

	blocked := decodePandoraExtendQuote(json.RawMessage(`{
		"box_instance_id":"b1","extend_cost":null,"can_extend":false,
		"reason":"event_excluded","expire_at":"2026-11-12T12:00:00.000Z",
		"new_expire_at":null}`))
	if !blocked.Known || blocked.CanExtend || blocked.CostKnown || blocked.NewExpireAt != "" {
		t.Fatalf("不可延期时 null 不能当 0：%+v", blocked)
	}
	if got := pandoraExtendReasonText(blocked.Reason); got != "这个事件不支持延期" {
		t.Errorf("reason 文案 = %q", got)
	}
	for reason, want := range map[string]string{
		"not_applied": "事件尚未生效，暂时不能延期",
		"expired":     "事件已过期，不能延期",
		"task_ended":  "关联任务已结束，不能延期",
	} {
		if got := pandoraExtendReasonText(reason); got != want {
			t.Errorf("reason %q 文案 = %q，期望 %q", reason, got, want)
		}
	}
	if got := pandoraCoinsText(300); got != "300" {
		t.Errorf("金币文案 = %q，期望 300", got)
	}
}

func TestDecodePandoraTodayActiveBoxInstanceID(t *testing.T) {
	st := decodePandoraStatus(json.RawMessage(`{
		"has_box":false,"can_open":true,"opened_today":false,
		"active_box_instance_id":"cross-day-box"}`))
	if !st.Known || st.ActiveBoxInstanceID != "cross-day-box" {
		t.Fatalf("跨天盒子编号解码不对：%+v", st)
	}
	none := decodePandoraStatus(json.RawMessage(`{"has_box":false,"can_open":true}`))
	if none.ActiveBoxInstanceID != "" {
		t.Errorf("没有 active_box_instance_id 时不应猜一个：%+v", none)
	}
	if got := pandoraExtendInstanceID(&pandoraState{status: st}); got != "cross-day-box" {
		t.Errorf("延期定位 = %q，应优先用跨天事件", got)
	}
}

// 进入弹窗时预取一次只读报价，卡片直接显示金币数；点「延期」只进确认，
// 确认按钮带新幂等键发 POST，服务端改价时以 extend 响应的 cost 为准。
func TestPandoraExtendQuoteThenCharge(t *testing.T) {
	freezePandoraNow(t)
	var mu sync.Mutex
	var queries, bodies, keys, auths []string
	var quoteGETs, extendPOSTs, todayGETs atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auths = append(auths, r.Header.Get("Authorization"))
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/pandora/today":
			todayGETs.Add(1)
			_, _ = io.WriteString(w, envelopeJSON(`{
				"has_box":true,"can_open":false,"opened_today":true,
				"next_open_at":"2026-11-13T12:00:00.000Z",
				"box":{"box_instance_id":"b1","event_name":"金币雨",
					"event_title":"获得 67 金币。","rarity":"bronze",
					"reroll_used":1,"reroll_limit":1,
					"expire_at":"2026-11-13T12:00:00.000Z"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/pandora/extend-cost":
			quoteGETs.Add(1)
			mu.Lock()
			queries = append(queries, r.URL.RawQuery)
			mu.Unlock()
			if got := r.URL.Query().Get("box_instance_id"); got != "b1" {
				t.Errorf("报价查询参数不对：%s", r.URL.RawQuery)
			}
			_, _ = io.WriteString(w, envelopeJSON(`{
				"box_instance_id":"b1","extend_cost":300,"can_extend":true,"reason":null,
				"expire_at":"2026-11-13T12:00:00.000Z",
				"new_expire_at":"2026-11-14T12:00:00.000Z"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/pandora/extend":
			extendPOSTs.Add(1)
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			bodies = append(bodies, string(body))
			keys = append(keys, r.Header.Get("Idempotency-Key"))
			mu.Unlock()
			if !strings.Contains(string(body), `"box_instance_id":"b1"`) {
				t.Errorf("延期请求体不对：%s", body)
			}
			// 模拟两次请求之间涨价：提示必须以响应的 cost 为准。
			_, _ = io.WriteString(w, envelopeJSON(`{
				"box_instance_id":"b1","cost":350,"next_cost":400,
				"new_expire_at":"2026-11-14T12:00:00.000Z","message":"延期成功"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := pandoraTestApp(t, true)
	a.client.Base = srv.URL + "/api"
	a.client.HTTP = srv.Client()
	a.showPandora()
	waitPandora(t, "今日状态", func() bool {
		return a.pandora != nil && a.pandora.loaded && a.pandora.status.BoxKnown
	})
	waitPandora(t, "预取延期报价", func() bool { return a.pandora.extend.quote.Known })
	if quoteGETs.Load() != 1 {
		t.Fatalf("进入弹窗后报价请求 %d 次，期望 1", quoteGETs.Load())
	}

	tt := pandoraCardTester(a, 420, 400)
	tt.Frame()
	if _, ok := tt.Find("延期"); !ok {
		t.Fatalf("卡片里没有延期入口：%q", tt.Texts())
	}
	for _, want := range []string{"消耗 300 金币延期", "有效期至"} {
		if !tt.HasText(want) {
			t.Errorf("报价卡片缺少 %q：%q", want, tt.Texts())
		}
	}
	for _, gone := range []string{"查询不扣金币", "确认后扣费", "不可撤销"} {
		if tt.HasText(gone) {
			t.Errorf("卡片里还有多余文案 %q：%q", gone, tt.Texts())
		}
	}
	if err := tt.Click("延期"); err != nil {
		t.Fatalf("点延期失败：%v", err)
	}
	if !a.pandora.extend.confirm {
		t.Fatal("点延期没有进入确认")
	}
	if quoteGETs.Load() != 1 {
		t.Fatalf("点延期又查了报价：%d 次", quoteGETs.Load())
	}

	tt = pandoraCardTester(a, 420, 400)
	tt.Frame()
	if !tt.HasText("消耗 300 金币延期") {
		t.Errorf("确认面板缺少价格：%q", tt.Texts())
	}
	if err := tt.Click("消耗 300 金币延期"); err != nil {
		t.Fatalf("点确认延期失败：%v", err)
	}
	waitPandora(t, "延期完成", func() bool {
		return !a.pandora.extend.busy && pandoraHasToast(a, "已消耗 350 金币延期")
	})
	waitPandora(t, "延期后校准", func() bool { return todayGETs.Load() >= 2 })
	if extendPOSTs.Load() != 1 {
		t.Errorf("延期请求 %d 次，期望 1", extendPOSTs.Load())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(queries) != 1 || queries[0] != "box_instance_id=b1" {
		t.Errorf("报价查询 = %v", queries)
	}
	if len(bodies) != 1 || len(keys) != 1 || keys[0] == "" {
		t.Errorf("延期写请求体 / 幂等键不对：%v %v", bodies, keys)
	}
	for _, h := range auths {
		if h != "Bearer tok" {
			t.Errorf("延期请求缺少令牌：%q", h)
		}
	}
	if a.pandora.extend.confirm || a.pandora.extend.quote.Known {
		t.Error("延期完成后确认面板没有收起")
	}
}

// 抽到盒子和重新进入弹窗时各取一次报价；today 校准、点延期都不重复查询。
func TestPandoraExtendQuotePrefetchedOnDrawAndReentry(t *testing.T) {
	freezePandoraNow(t)
	var mu sync.Mutex
	opened, rerolled := false, false
	var quoteGETs, todayGETs atomic.Int32
	var queried []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/pandora/today":
			todayGETs.Add(1)
			mu.Lock()
			o, rr := opened, rerolled
			mu.Unlock()
			if !o {
				_, _ = io.WriteString(w, envelopeJSON(`{"has_box":false,"can_open":true,"opened_today":false}`))
				return
			}
			id, name, used := "b1", "金币雨", 0
			if rr {
				id, name, used = "b2", "头像翻转", 1
			}
			_, _ = fmt.Fprintf(w, envelopeJSON(`{
				"has_box":true,"can_open":false,"opened_today":true,
				"box":{"box_instance_id":"%s","event_name":"%s","rarity":"bronze",
					"reroll_used":%d,"reroll_limit":1,
					"reroll_deadline_at":"2026-11-12T16:00:00.000Z",
					"expire_at":"2026-11-13T16:00:00.000Z"}}`), id, name, used)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/pandora/open":
			mu.Lock()
			opened = true
			mu.Unlock()
			_, _ = io.WriteString(w, envelopeJSON(`{"box":{
				"box_instance_id":"b1","event_name":"金币雨","rarity":"bronze",
				"reroll_used":0,"reroll_limit":1,
				"reroll_deadline_at":"2026-11-12T16:00:00.000Z",
				"expire_at":"2026-11-13T16:00:00.000Z"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/pandora/reroll":
			mu.Lock()
			rerolled = true
			mu.Unlock()
			_, _ = io.WriteString(w, envelopeJSON(`{"box":{
				"box_instance_id":"b2","event_name":"头像翻转","rarity":"silver",
				"reroll_used":1,"reroll_limit":1,
				"expire_at":"2026-11-13T16:00:00.000Z"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/pandora/extend-cost":
			quoteGETs.Add(1)
			id := r.URL.Query().Get("box_instance_id")
			mu.Lock()
			queried = append(queried, id)
			mu.Unlock()
			cost := 300
			if id == "b2" {
				cost = 450
			}
			_, _ = fmt.Fprintf(w, envelopeJSON(`{"box_instance_id":"%s","extend_cost":%d,
				"can_extend":true,"reason":null,"new_expire_at":"2026-11-14T16:00:00.000Z"}`), id, cost)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := pandoraTestApp(t, true)
	a.client.Base = srv.URL + "/api"
	a.client.HTTP = srv.Client()
	a.showPandora()
	waitPandora(t, "抽卡状态", func() bool {
		return a.pandora != nil && a.pandora.loaded && a.pandora.status.CanOpen
	})
	if quoteGETs.Load() != 0 {
		t.Fatalf("还没抽到盒子就查了报价：%d 次", quoteGETs.Load())
	}

	a.openPandoraBox()
	waitPandora(t, "开盒后报价", func() bool {
		return a.pandora.extend.quote.InstanceID == "b1" && quoteGETs.Load() == 1
	})
	waitPandora(t, "开盒状态校准", func() bool { return todayGETs.Load() >= 2 })
	if quoteGETs.Load() != 1 {
		t.Fatalf("开盒后报价查了 %d 次，期望 1", quoteGETs.Load())
	}

	a.pandora.open = false
	a.openPandoraModal()
	waitPandora(t, "重入弹窗报价", func() bool { return quoteGETs.Load() == 2 })

	a.rerollPandoraBox()
	waitPandora(t, "重抽后报价", func() bool {
		return a.pandora.extend.quote.InstanceID == "b2" && quoteGETs.Load() == 3
	})
	waitPandora(t, "重抽状态校准", func() bool { return todayGETs.Load() >= 3 })
	if quoteGETs.Load() != 3 {
		t.Fatalf("重抽后报价查了 %d 次，期望 3", quoteGETs.Load())
	}

	a.pandora.open = false
	a.openPandoraModal()
	waitPandora(t, "二次重入报价", func() bool { return quoteGETs.Load() == 4 })

	mu.Lock()
	defer mu.Unlock()
	if len(queried) != 4 || queried[0] != "b1" || queried[1] != "b1" ||
		queried[2] != "b2" || queried[3] != "b2" {
		t.Errorf("报价查询实例 = %v，期望 b1 b1 b2 b2", queried)
	}
}

// 服务端明确说不能延期时不弹确认、不扣币，原因按 reason 展示。
func TestPandoraExtendBlockedReason(t *testing.T) {
	freezePandoraNow(t)
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/pandora/today":
			_, _ = io.WriteString(w, envelopeJSON(`{
				"has_box":true,"can_open":false,"opened_today":true,
				"box":{"box_instance_id":"b1","event_name":"金币雨",
					"reroll_used":1,"reroll_limit":1,
					"expire_at":"2026-11-13T12:00:00.000Z"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/pandora/extend-cost":
			_, _ = io.WriteString(w, envelopeJSON(`{
				"box_instance_id":"b1","extend_cost":null,"can_extend":false,
				"reason":"event_excluded","expire_at":"2026-11-13T12:00:00.000Z",
				"new_expire_at":null}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/pandora/extend":
			posts.Add(1)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := pandoraTestApp(t, true)
	a.client.Base = srv.URL + "/api"
	a.client.HTTP = srv.Client()
	a.showPandora()
	waitPandora(t, "今日状态", func() bool {
		return a.pandora != nil && a.pandora.loaded && a.pandora.status.BoxKnown
	})
	waitPandora(t, "不能延期的报价", func() bool { return a.pandora.extend.quote.Known })
	if a.pandora.extend.confirm {
		t.Error("不能延期时不该弹确认面板")
	}
	tt := pandoraCardTester(a, 420, 400)
	tt.Frame()
	tt = pandoraCardTester(a, 420, 400)
	tt.Frame()
	if !tt.HasText("这个事件不支持延期") {
		t.Errorf("没有展示不能延期的原因：%q", tt.Texts())
	}
	if posts.Load() != 0 || a.authGate.open {
		t.Errorf("不能延期却发了写请求 / 弹了授权：posts=%d gate=%v", posts.Load(), a.authGate.open)
	}
}

// 报价端点是「需开通」的只读能力：403 insufficient_scope 时只降级说明，
// 用户已经有 read:economy，不该被送进注定失败的重新授权。
func TestPandoraExtendQuoteUngranted(t *testing.T) {
	freezePandoraNow(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/pandora/today":
			_, _ = io.WriteString(w, envelopeJSON(`{
				"has_box":true,"can_open":false,"opened_today":true,
				"box":{"box_instance_id":"b1","event_name":"金币雨",
					"reroll_used":1,"reroll_limit":1}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/pandora/extend-cost":
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"c":403,"code":"insufficient_scope",
				"required_scope":["read:economy"],"m":"未开通","d":null}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := pandoraTestApp(t, true)
	a.client.Base = srv.URL + "/api"
	a.client.HTTP = srv.Client()
	a.showPandora()
	waitPandora(t, "今日状态", func() bool {
		return a.pandora != nil && a.pandora.loaded && a.pandora.status.BoxKnown
	})
	waitPandora(t, "报价未开通", func() bool { return a.pandora.extend.err != "" })
	tt := pandoraCardTester(a, 420, 400)
	tt.Frame()
	if !tt.HasText("延期报价未开通") {
		t.Errorf("没有降级说明：%q", tt.Texts())
	}
	if a.authGate.open {
		t.Error("已有 read:economy 时不该弹授权框")
	}
}

// 延期缺 write:economy 时走全局授权链路，且不自动重跑扣费。
func TestPandoraExtendNeedsAuthorization(t *testing.T) {
	freezePandoraNow(t)
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/pandora/today":
			_, _ = io.WriteString(w, envelopeJSON(`{
				"has_box":true,"can_open":false,"opened_today":true,
				"box":{"box_instance_id":"b1","event_name":"金币雨",
					"reroll_used":1,"reroll_limit":1,
					"expire_at":"2026-11-13T12:00:00.000Z"}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/pandora/extend-cost":
			_, _ = io.WriteString(w, envelopeJSON(`{
				"box_instance_id":"b1","extend_cost":300,"can_extend":true,"reason":null,
				"expire_at":"2026-11-13T12:00:00.000Z",
				"new_expire_at":"2026-11-14T12:00:00.000Z"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/pandora/extend":
			posts.Add(1)
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"c":403,"code":"insufficient_scope",
				"required_scope":["write:economy"],"m":"缺少权限范围","d":null}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := pandoraTestApp(t, true)
	a.client.Base = srv.URL + "/api"
	a.client.HTTP = srv.Client()
	a.showPandora()
	waitPandora(t, "今日状态", func() bool {
		return a.pandora != nil && a.pandora.loaded && a.pandora.status.BoxKnown
	})
	waitPandora(t, "延期报价", func() bool {
		return pandoraExtendQuoteReady(a.pandora.extend.quote)
	})
	tt := pandoraCardTester(a, 420, 400)
	tt.Frame()
	if err := tt.Click("延期"); err != nil {
		t.Fatal(err)
	}
	tt = pandoraCardTester(a, 420, 400)
	tt.Frame()
	if err := tt.Click("消耗 300 金币延期"); err != nil {
		t.Fatal(err)
	}
	waitPandora(t, "授权弹窗", func() bool { return a.authGate.open })
	if len(a.authGate.need.Scopes) != 1 || a.authGate.need.Scopes[0] != "write:economy" {
		t.Errorf("授权弹窗缺少 write:economy：%+v", a.authGate.need)
	}
	if posts.Load() != 1 || a.pandora.extend.confirm {
		t.Errorf("授权失败后状态不对：posts=%d confirm=%v", posts.Load(), a.pandora.extend.confirm)
	}
}

// 窄卡片里延期入口与确认按钮都要够得着；确认面板在卡片内展开，不叠 Modal。
func TestPandoraExtendFitsNarrowCard(t *testing.T) {
	freezePandoraNow(t)
	a := pandoraTestApp(t, false)
	a.pandora = &pandoraState{loaded: true, status: pandoraStatus{
		Known: true, FlagsKnown: true, HasBox: true, OpenedToday: true,
		BoxKnown: true,
		Box: pandoraBox{InstanceID: "b1", EventName: "金币雨", Rarity: "bronze",
			RerollUsed: 1, RerollLimit: 1, CountersKnown: true,
			ExpireAt: "2026-11-13T12:00:00.000Z"},
	}}
	tt := pandoraCardTester(a, 360, 320)
	tt.Frame()
	r, ok := tt.Find("延期")
	if !ok {
		t.Fatalf("窄卡片里没有延期入口：%q", tt.Texts())
	}
	if r.X < 0 || r.Y < 0 || r.X+r.W > 361 || r.Y+r.H > 321 {
		t.Errorf("延期入口超出边界：%v", r)
	}

	a.pandora.extend.quote = pandoraExtendQuote{
		Known: true, CanExtend: true, Cost: 300, CostKnown: true, InstanceID: "b1",
		NewExpireAt: "2026-11-14T12:00:00.000Z",
	}
	a.pandora.extend.confirm = true
	tt = pandoraCardTester(a, 360, 360)
	tt.Frame()
	if !tt.HasText("消耗 300 金币延期") {
		t.Fatalf("确认面板没展开：%q", tt.Texts())
	}
	if _, ok := tt.Find("取消"); !ok {
		t.Errorf("确认面板没有取消按钮：%q", tt.Texts())
	}
}

// 延期的一读一写都走配置的代理，不能自己建客户端。
func TestPandoraExtendUsesConfiguredProxy(t *testing.T) {
	clearProxyEnv(t)
	var mu sync.Mutex
	var paths, bodies, queries []string
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.Path)
		queries = append(queries, r.URL.RawQuery)
		bodies = append(bodies, string(body))
		mu.Unlock()
		_, _ = fmt.Fprint(w, envelopeJSON(`{"extend_cost":300,"can_extend":true,
			"box_instance_id":"b1","cost":300,"new_expire_at":"2026-11-14T12:00:00.000Z"}`))
	}))
	defer proxySrv.Close()

	p := newProxyManager(t.TempDir())
	if err := p.Save(proxyConfig{Mode: proxyManual, URL: proxySrv.URL}); err != nil {
		t.Fatal(err)
	}
	c := &Client{
		Proxy:  p,
		Base:   "http://upstream.invalid/api",
		bearer: func() string { return "tok" },
	}
	quote, err := c.fetchPandoraExtendCost(context.Background(), "b1")
	if err != nil {
		t.Fatalf("经代理查询延期报价失败：%v", err)
	}
	if !quote.CanExtend || !quote.CostKnown || quote.Cost != 300 {
		t.Errorf("报价解码不对：%+v", quote)
	}
	res, err := c.extendPandora(context.Background(), "k1", "b1")
	if err != nil {
		t.Fatalf("经代理提交延期失败：%v", err)
	}
	if !res.CostKnown || res.Cost != 300 {
		t.Errorf("扣费解码不对：%+v", res)
	}

	mu.Lock()
	defer mu.Unlock()
	want := []string{
		"GET /api/v1/pandora/extend-cost",
		"POST /api/v1/pandora/extend",
	}
	if len(paths) != len(want) {
		t.Fatalf("代理收到的请求 = %v，期望 %v", paths, want)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Errorf("第 %d 次请求 = %s，期望 %s", i+1, paths[i], want[i])
		}
	}
	if queries[0] != "box_instance_id=b1" || !strings.Contains(bodies[1], `"box_instance_id":"b1"`) {
		t.Errorf("延期请求参数不对：%v %v", queries, bodies)
	}
}

// 报价里的新到期时间只用于展示；缺字段时不能画成 1970 或空串。
func TestPandoraExtendHintWithoutNewExpire(t *testing.T) {
	got := pandoraExtendHint(pandoraExtendQuote{
		Known: true, CanExtend: true, Cost: 300, CostKnown: true,
	})
	if got != "消耗 300 金币延期" {
		t.Errorf("提示 = %q", got)
	}
	if hint := pandoraExtendHint(pandoraExtendQuote{}); hint != "" {
		t.Errorf("报价未就绪时不应写多余文案：%q", hint)
	}
}
