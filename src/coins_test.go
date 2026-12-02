package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func waitCoin(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("等待超时：%s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func coinTestClient(t *testing.T, srv *httptest.Server) *app {
	t.Helper()
	a := testApp(t)
	a.client.Base = srv.URL + "/api"
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer", Scope: "read:economy"}); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestDecodeCoinTransactionPage(t *testing.T) {
	d := json.RawMessage(`{
		"items": [
			{"id":"c1","reason":"checkin","amount":5,"created_at":"2026-11-12T02:00:00Z",
			 "check_data":{"outcome":"success","roll":12}},
			{"id":"c2","reason":"badge_equip","amount":-20,"base_amount":-20,
			 "discount_info":{"discounted_by":"badge","base_amount":-30,"discount_num":0.67},
			 "relate_path":"/post/work/ABCD1234","relate_title":"一个帖子",
			 "relate_comment":"整段评论","from_user":{"username":"jimmy"},"is_alias":true,
			 "created_at":"2026-11-11T02:00:00Z"}
		],
		"total": 42, "page": 2, "limit": 20, "total_pages": 3
	}`)
	page := decodeCoinTransactionPage(d, 1)
	if page.Total != 42 || page.Page != 2 || page.Limit != 20 || page.TotalPages != 3 {
		t.Fatalf("分页字段不对：%+v", page)
	}
	if len(page.Items) != 2 {
		t.Fatalf("流水条数不对：%+v", page.Items)
	}
	if page.Items[0].Reason != "checkin" || page.Items[0].Amount != 5 || len(page.Items[0].CheckData) == 0 {
		t.Errorf("签到流水解析不对：%+v", page.Items[0])
	}
	tx := page.Items[1]
	if tx.Amount != -20 || tx.BaseAmount != -30 || !tx.HasDiscount {
		t.Errorf("折扣字段解析不对：%+v", tx)
	}
	if tx.RelateTitle != "一个帖子" || tx.RelateComment != "整段评论" || tx.FromUser != "jimmy" || !tx.IsAlias {
		t.Errorf("关联字段解析不对：%+v", tx)
	}
	income, expense, net := coinTotals(page.Items)
	if income != 5 || expense != 20 || net != -15 {
		t.Errorf("今日合计不对：income=%v expense=%v net=%v", income, expense, net)
	}
}

func TestDecodeCoinSignAndRanking(t *testing.T) {
	sign := decodeCoinSign(json.RawMessage(`{"signed":true,"streak":6,"coins":12}`))
	if !sign.Known || !sign.Signed || sign.Streak != 6 || sign.Coins != 12 {
		t.Errorf("签到状态解析不对：%+v", sign)
	}
	old := coinNow
	coinNow = func() time.Time { return time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC) }
	defer func() { coinNow = old }()
	sign = decodeCoinSign(json.RawMessage(`{"sign_date":"2026-11-12"}`))
	if !sign.Known || !sign.Signed {
		t.Errorf("只有 sign_date 时也应识别为今天已签到：%+v", sign)
	}
	// coins 也可能是余额：只有明确写了奖励字段才允许当成「获得」展示。
	reward := decodeCoinSign(json.RawMessage(`{"signed":true,"streak":6,"reward_coins":5}`))
	if !reward.RewardKnown || reward.Coins != 5 {
		t.Errorf("明确的奖励字段没有识别：%+v", reward)
	}
	ambiguous := decodeCoinSign(json.RawMessage(`{"signed":true,"coins":1234}`))
	if ambiguous.RewardKnown {
		t.Errorf("coins 不应被当成明确的签到奖励：%+v", ambiguous)
	}

	ranking := decodeCoinRanking(json.RawMessage(`[
		{"username":"bopomofo","balance":1139778,"rank":1,"is_pro":true,
		 "avatar_url":"https://x/a.png"},
		{"username":"jimmy","balance":88,"rank":2,"avatar":"https://x/b.png"}
	]`))
	if len(ranking) != 2 || ranking[0].Rank != 1 || ranking[0].Balance != 1139778 || !ranking[0].IsPro {
		t.Errorf("排行榜解析不对：%+v", ranking)
	}
	if ranking[1].Username != "jimmy" || ranking[1].Balance != 88 {
		t.Errorf("排行榜第二项不对：%+v", ranking[1])
	}
	// 头像字段名与其他头像入口统一：avatar_url / avatar 都要认，
	// 不能因为排行榜少读一种拼写就显示成空白。
	if ranking[0].AvatarURL != "https://x/a.png" || ranking[1].AvatarURL != "https://x/b.png" {
		t.Errorf("排行榜头像字段没认全：%q / %q", ranking[0].AvatarURL, ranking[1].AvatarURL)
	}
}

func TestCoinRangeDatesUseShanghaiDays(t *testing.T) {
	old := coinNow
	coinNow = func() time.Time {
		return time.Date(2026, 11, 12, 23, 30, 0, 0, time.FixedZone("UTC+8", 8*3600))
	}
	defer func() { coinNow = old }()

	if s, e := coinRangeDates(coinRangeToday); s != "2026-11-12" || e != "2026-11-12" {
		t.Errorf("今天范围不对：%s ~ %s", s, e)
	}
	if s, e := coinRangeDates(coinRange7Days); s != "2026-11-06" || e != "2026-11-12" {
		t.Errorf("近 7 天范围不对：%s ~ %s", s, e)
	}
	if s, e := coinRangeDates(coinRange30Days); s != "2026-10-14" || e != "2026-11-12" {
		t.Errorf("近 30 天范围不对：%s ~ %s", s, e)
	}
	if coinMonthStart() != "2026-11-01" {
		t.Errorf("本月起点不对：%s", coinMonthStart())
	}
	if coinYearStart() != "2025-11-12" {
		t.Errorf("近一年起点不对：%s", coinYearStart())
	}
}

func TestCoinBreakdownDatesUseChosenRange(t *testing.T) {
	old := coinNow
	coinNow = func() time.Time {
		return time.Date(2026, 11, 12, 23, 30, 0, 0, time.FixedZone("UTC+8", 8*3600))
	}
	defer func() { coinNow = old }()

	cases := []struct {
		name       string
		r          int
		registered string
		wantStart  string
	}{
		{"本月", coinBreakdownMonth, "2023-04-05", "2026-11-01"},
		{"近一年", coinBreakdownYear, "2023-04-05", "2025-11-12"},
		{"注册至今", coinBreakdownAll, "2023-04-05", "2023-04-05"},
	}
	for _, tc := range cases {
		start, end := coinBreakdownDates(tc.r, tc.registered)
		if start != tc.wantStart || end != "2026-11-12" {
			t.Errorf("%s 区间 = %s ~ %s，期望 %s ~ 2026-11-12", tc.name, start, end, tc.wantStart)
		}
	}
}

func TestCoinRegisteredDateConvertsToShanghaiDay(t *testing.T) {
	// 注册时间是 UTC 的傍晚：按东八区已经是第二天，start_date 要用第二天。
	if got := coinRegisteredDate("2024-02-29T18:30:00Z"); got != "2024-03-01" {
		t.Errorf("注册日期 = %s，期望 2024-03-01", got)
	}
	if got := coinRegisteredDate("2024-02-01 08:00:00"); got != "2024-02-01" {
		t.Errorf("空格分隔的注册日期 = %s，期望 2024-02-01", got)
	}
	if got := coinRegisteredDate("不是时间"); got != "" {
		t.Errorf("无法解析时该给空串，实际 %q", got)
	}
}

func TestCoinClientFetchesRegisteredDate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/me" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, envelopeJSON(`{"username":"jimmy","created_at":"2024-02-29T18:30:00Z"}`))
	}))
	defer srv.Close()
	a := coinTestClient(t, srv)
	d, err := a.client.fetchCoinRegisteredDate(t.Context())
	if err != nil || d != "2024-03-01" {
		t.Errorf("注册日期 = %q, %v，期望 2024-03-01", d, err)
	}
}

func TestCoinClientReadsAllEndpoints(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.URL.Path] = r.URL.RawQuery
		mu.Unlock()
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("%s 缺少令牌：%q", r.URL.Path, got)
		}
		switch r.URL.Path {
		case "/api/v1/me/coins/balance":
			_, _ = io.WriteString(w, envelopeJSON(`{"coins":1234}`))
		case "/api/v1/me/coins/balance-with-ranking":
			_, _ = io.WriteString(w, envelopeJSON(`{"coins":1234,"rank":7}`))
		case "/api/v1/me/coins/transactions":
			if r.URL.Query().Get("page") != "1" || r.URL.Query().Get("start_date") != "2026-11-01" {
				t.Errorf("流水参数不对：%v", r.URL.Query())
			}
			_, _ = io.WriteString(w, envelopeJSON(`{"items":[{"id":"x","reason":"post","amount":10}],"total":1,"page":1,"limit":20,"total_pages":1}`))
		case "/api/v1/me/coins/today-transaction":
			_, _ = io.WriteString(w, envelopeJSON(`[{"id":"t","reason":"checkin","amount":5}]`))
		case "/api/v1/me/coins/daily-flow":
			_, _ = io.WriteString(w, envelopeJSON(`[{"date":"2026-11-12","income":5,"expense":2,"net":3}]`))
		case "/api/v1/me/coins/expense-breakdown":
			if r.URL.Query().Get("flow_type") != "income" {
				t.Errorf("分类 flow_type 不对：%v", r.URL.Query())
			}
			_, _ = io.WriteString(w, envelopeJSON(`[{"reason":"checkin","amount":5,"ratio":0.5}]`))
		case "/api/v1/me/sign":
			_, _ = io.WriteString(w, envelopeJSON(`{"signed":true,"streak":3}`))
		case "/api/v1/coins/ranking":
			if got := r.URL.Query().Get("limit"); got != "200" {
				t.Errorf("金币榜 limit = %q，期望 200", got)
			}
			_, _ = io.WriteString(w, envelopeJSON(`[{"username":"jimmy","balance":99,"rank":2}]`))
		case "/api/v1/pandora/today":
			_, _ = io.WriteString(w, envelopeJSON(`{"has_box":true,"can_open":true,"box":{"event_title":"翻转"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	a := coinTestClient(t, srv)
	ctx := t.Context()

	if coins, err := a.client.fetchCoinBalance(ctx); err != nil || coins != 1234 {
		t.Errorf("余额 = %d, %v", coins, err)
	}
	if coins, rank, err := a.client.fetchCoinBalanceRanking(ctx); err != nil || coins != 1234 || rank != 7 {
		t.Errorf("余额+排名 = %d/%d, %v", coins, rank, err)
	}
	page, err := a.client.fetchCoinTransactions(ctx, 1, "2026-11-01", "", "")
	if err != nil || len(page.Items) != 1 || page.Items[0].Amount != 10 {
		t.Errorf("流水 = %+v, %v", page, err)
	}
	today, err := a.client.fetchCoinTodayTransactions(ctx)
	if err != nil || len(today) != 1 || today[0].Amount != 5 {
		t.Errorf("今日明细 = %+v, %v", today, err)
	}
	daily, err := a.client.fetchCoinDailyFlow(ctx, "2026-11-01", "2026-11-12")
	if err != nil || len(daily) != 1 || daily[0].Net != 3 {
		t.Errorf("按日聚合 = %+v, %v", daily, err)
	}
	breakdown, err := a.client.fetchCoinBreakdown(ctx, "2026-11-01", "2026-11-12", "income")
	if err != nil || len(breakdown) != 1 || breakdown[0].Amount != 5 {
		t.Errorf("分类 = %+v, %v", breakdown, err)
	}
	sign, err := a.client.fetchCoinSign(ctx)
	if err != nil || !sign.Signed || sign.Streak != 3 {
		t.Errorf("签到 = %+v, %v", sign, err)
	}
	ranking, err := a.client.fetchCoinRanking(ctx)
	if err != nil || len(ranking) != 1 || ranking[0].Balance != 99 {
		t.Errorf("排行 = %+v, %v", ranking, err)
	}
	pandora, err := a.client.fetchCoinPandora(ctx)
	if err != nil || !pandora.Known || !pandora.CanOpen || pandora.EventTitle != "翻转" {
		t.Errorf("盲盒 = %+v, %v", pandora, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 9 {
		t.Errorf("应请求 9 个只读端点，实际 %d：%v", len(seen), seen)
	}
}

func TestCoinHistoryRangeSendsDateFilter(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/me/coins/transactions" {
			http.NotFound(w, r)
			return
		}
		got = r.URL.RawQuery
		_, _ = io.WriteString(w, envelopeJSON(`{"items":[{"id":"h1","reason":"post","amount":10,"relate_title":"帖子"}],"total":1,"page":1,"limit":20,"total_pages":1}`))
	}))
	defer srv.Close()
	a := coinTestClient(t, srv)
	old := coinNow
	coinNow = func() time.Time { return time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC) }
	defer func() { coinNow = old }()
	a.coins.historyRange = coinRange7Days
	a.loadCoinHistory(1)
	waitCoin(t, "流水加载", func() bool { return a.coins.historyLoaded })
	if !strings.Contains(got, "start_date=2026-11-06") || !strings.Contains(got, "end_date=2026-11-12") {
		t.Errorf("历史筛选没有带上日期：%s", got)
	}
	if len(a.coins.historyItems) != 1 || a.coins.historyItems[0].RelateTitle != "帖子" {
		t.Errorf("历史流水没有解析：%+v", a.coins.historyItems)
	}
}

// 类型过滤的选项就是流水行里的文案：第一项是「全部类型」，其余按服务端的
// reason 机器码成对给出；每个标签都能翻回机器码，标签之间不重复。
func TestCoinReasonFilterOptionsMapToCodes(t *testing.T) {
	if len(coinReasonOptions) != len(coinReasons)+1 || coinReasonOptions[0] != coinReasonAll {
		t.Fatalf("类型过滤选项不对：%q", coinReasonOptions)
	}
	if coinReasonCode(coinReasonAll) != "" || coinReasonCode("") != "" || coinReasonCode("没有这一类") != "" {
		t.Error("「全部类型」与不认识的标签都应表示不筛选")
	}
	labels := map[string]bool{}
	for i, r := range coinReasons {
		if coinReasonOptions[i+1] != r.Label {
			t.Errorf("第 %d 个选项是 %q，期望 %q", i+1, coinReasonOptions[i+1], r.Label)
		}
		if coinReasonLabels[r.Code] != r.Label || coinReasonLabel(r.Code) != r.Label {
			t.Errorf("reason %q 的文案不一致：%q / %q", r.Code, coinReasonLabels[r.Code], coinReasonLabel(r.Code))
		}
		if labels[r.Label] {
			t.Errorf("类型过滤里有两个 %q，反查机器码会有歧义", r.Label)
		}
		labels[r.Label] = true
		if got := coinReasonCode(r.Label); got != r.Code {
			t.Errorf("%q 反查为 %q，期望 %q", r.Label, got, r.Code)
		}
	}
	// 未知 reason 仍按机器码展示，不会被吞掉。
	if got := coinReasonLabel("brand_new_reason"); got != "brand_new_reason" {
		t.Errorf("未知 reason 应原样展示，得到 %q", got)
	}
}

// 流水请求要同时带上日期与 reason：切换类型不只是本地过滤，而是重新问服务端。
func TestCoinHistoryReasonFilterSendsReason(t *testing.T) {
	var mu sync.Mutex
	queries := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/me/coins/transactions" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		queries = append(queries, r.URL.RawQuery)
		mu.Unlock()
		_, _ = io.WriteString(w, envelopeJSON(`{"items":[{"id":"h1","reason":"checkin","amount":5}],"total":1,"page":1,"limit":20,"total_pages":1}`))
	}))
	defer srv.Close()
	a := coinTestClient(t, srv)
	old := coinNow
	coinNow = func() time.Time { return time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC) }
	defer func() { coinNow = old }()

	a.coins.historyRange = coinRange7Days
	a.coins.historyReason = "签到"
	a.loadCoinHistory(1)
	waitCoin(t, "按类型筛选流水", func() bool { return a.coins.historyLoaded })

	mu.Lock()
	got := queries
	mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("应请求 1 次流水，实际 %d：%v", len(got), got)
	}
	q := got[0]
	for _, want := range []string{"page=1", "reason=checkin", "start_date=2026-11-06", "end_date=2026-11-12"} {
		if !strings.Contains(q, want) {
			t.Errorf("类型筛选请求缺少 %q：%s", want, q)
		}
	}

	// 回到「全部类型」后不再带 reason。
	a.coins.historyReason = coinReasonAll
	a.loadCoinHistory(1)
	waitCoin(t, "取消类型筛选", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(queries) == 2
	})
	mu.Lock()
	got = queries
	mu.Unlock()
	if strings.Contains(got[1], "reason=") {
		t.Errorf("全部类型不该带 reason：%s", got[1])
	}
}

// 点「近 7 天」要真的重新拉第一页：分段控件在 Changed 报告前就写好了新值，
// 切换逻辑不能因为「值没变」就跳过。
func TestCoinHistoryRangeClickReloads(t *testing.T) {
	var mu sync.Mutex
	queries := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/me/coins/transactions" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		queries = append(queries, r.URL.RawQuery)
		mu.Unlock()
		_, _ = io.WriteString(w, envelopeJSON(`{"items":[{"id":"h1","reason":"post","amount":10}],"total":1,"page":1,"limit":20,"total_pages":1}`))
	}))
	defer srv.Close()
	a := coinTestClient(t, srv)
	old := coinNow
	coinNow = func() time.Time { return time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC) }
	defer func() { coinNow = old }()
	a.coins.view = coinViewHistory
	a.coins.baseLoaded = true
	a.coins.historyLoaded = true
	a.coins.historyItems = []coinTransaction{{ID: "x", Reason: "post", Amount: 1}}
	a.coins.historyPage, a.coins.historyTotalPages = 1, 1

	tt := ui.NewTester(a.coinWindowView, coinWindowWidth, coinWindowHeight)
	tt.Frame()
	if err := tt.Click("近 7 天"); err != nil {
		t.Fatalf("切换时间范围失败：%v", err)
	}
	tt.Frame()
	waitCoin(t, "时间范围重拉", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(queries) > 0
	})
	mu.Lock()
	got := queries[0]
	mu.Unlock()
	if !strings.Contains(got, "start_date=2026-11-06") || !strings.Contains(got, "end_date=2026-11-12") {
		t.Errorf("点时间范围没有带上日期：%s", got)
	}
}

// 流水页的类型下拉：选中「评论」后真的带上 reason=comment；「清除筛选」把
// 下拉切回「全部类型」并重新拉不带 reason 的流水。
func TestCoinHistoryReasonSelectFilters(t *testing.T) {
	var mu sync.Mutex
	queries := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/me/coins/transactions" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		queries = append(queries, r.URL.RawQuery)
		mu.Unlock()
		_, _ = io.WriteString(w, envelopeJSON(`{"items":[{"id":"h1","reason":"post","amount":10}],"total":1,"page":1,"limit":20,"total_pages":1}`))
	}))
	defer srv.Close()
	a := coinTestClient(t, srv)
	a.coins.view = coinViewHistory
	a.coins.baseLoaded = true
	a.coins.historyLoaded = true
	a.coins.historyItems = []coinTransaction{{ID: "x", Reason: "post", Amount: 1}}
	a.coins.historyPage, a.coins.historyTotalPages = 1, 1

	tt := ui.NewTester(a.coinWindowView, coinWinMinWidth, coinWinMinHeight)
	tt.Frame()
	if !tt.HasText(coinReasonAll) {
		t.Fatalf("流水页缺少类型下拉：%q", tt.Texts())
	}
	// 窗口缩到最小时，类型下拉也要完整落在窗口里。
	if r, ok := tt.Find("金币类型"); !ok {
		t.Fatalf("类型下拉没有可访问名：%q", tt.Texts())
	} else if r.X < 0 || r.X+r.W > coinWinMinWidth {
		t.Errorf("类型下拉超出 %d 宽的窗口：x=%.0f 宽 %.0f", coinWinMinWidth, r.X, r.W)
	}
	if err := tt.Click("金币类型"); err != nil {
		t.Fatalf("打开类型下拉失败：%v", err)
	}
	tt.Frame()
	if err := tt.Click("评论"); err != nil {
		t.Fatalf("选择类型失败：%v", err)
	}
	tt.Frame()
	waitCoin(t, "按评论筛选", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(queries) == 1
	})
	mu.Lock()
	got := queries[0]
	mu.Unlock()
	if !strings.Contains(got, "reason=comment") {
		t.Errorf("选中「评论」后请求缺少 reason=comment：%s", got)
	}
	if a.coins.historyReason != "评论" {
		t.Errorf("下拉没有停在「评论」：%q", a.coins.historyReason)
	}

	tt = ui.NewTester(a.coinWindowView, coinWindowWidth, coinWindowHeight)
	tt.Frame()
	if !tt.HasText("清除筛选") {
		t.Fatalf("选中类型后应出现清除入口：%q", tt.Texts())
	}
	if err := tt.Click("清除筛选"); err != nil {
		t.Fatalf("清除类型筛选失败：%v", err)
	}
	tt.Frame()
	waitCoin(t, "清除类型筛选", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(queries) == 2
	})
	mu.Lock()
	got = queries[1]
	mu.Unlock()
	if strings.Contains(got, "reason=") {
		t.Errorf("清除筛选后仍带 reason：%s", got)
	}
	if a.coins.historyReason != coinReasonAll {
		t.Errorf("清除后下拉应回到「%s」：%q", coinReasonAll, a.coins.historyReason)
	}
}

func TestCoinTodayFallsBackToTransactions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/me/coins/today-transaction":
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"c":403,"code":"insufficient_scope","required_scope":["read:economy"],"m":"未开通","d":null}`)
		case "/api/v1/me/coins/transactions":
			_, _ = io.WriteString(w, envelopeJSON(`{"items":[{"id":"t1","reason":"checkin","amount":8}],"total":1,"page":1,"limit":20,"total_pages":1}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	a := coinTestClient(t, srv)
	a.loadCoinToday()
	waitCoin(t, "今日明细回退", func() bool { return a.coins.todayLoaded })
	if a.coins.todayErr != "" {
		t.Fatalf("回退后不应有错误：%s", a.coins.todayErr)
	}
	if a.coins.todayFrom != "transactions" || len(a.coins.todayItems) != 1 {
		t.Errorf("没有回退到流水：%+v from=%s", a.coins.todayItems, a.coins.todayFrom)
	}
	if !strings.Contains(a.coins.todayNote, "未开通") {
		t.Errorf("缺少回退说明：%q", a.coins.todayNote)
	}
	if a.coins.todayIncome != 8 || a.coins.todayNet != 8 {
		t.Errorf("今日合计不对：%+v", a.coins)
	}
}

func TestCoinCoreScopeErrorOpensAuthGate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/me/coins/balance":
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"c":403,"code":"insufficient_scope","required_scope":["read:economy"],"m":"缺少权限范围","d":null}`)
		case "/api/v1/me/sign":
			_, _ = io.WriteString(w, envelopeJSON(`{"signed":false}`))
		default:
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"c":403,"code":"insufficient_scope","required_scope":["read:economy"],"m":"未开通","d":null}`)
		}
	}))
	defer srv.Close()
	a := coinTestClient(t, srv)
	a.loadCoinBase()
	waitCoin(t, "余额授权失败", func() bool { return a.coins.baseLoaded })
	if !a.authGate.open {
		t.Fatal("缺权限时应打开全局授权弹窗")
	}
	if len(a.authGate.need.Scopes) != 1 || a.authGate.need.Scopes[0] != "read:economy" {
		t.Errorf("授权弹窗缺少 read:economy：%+v", a.authGate.need)
	}
	if !a.coins.baseWait {
		t.Error("缺权限时应标记等待授权，避免每帧重发")
	}
	if a.coins.balanceErr != "" {
		t.Errorf("缺权限不应再显示普通错误：%q", a.coins.balanceErr)
	}
}

func TestCoinWindowRendersBalanceTodayHistoryStatsRanking(t *testing.T) {
	a := testApp(t)
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer", Username: "jimmy"}); err != nil {
		t.Fatal(err)
	}
	// 金币页是独立的金币窗口，既不在「我的」窗口里，也不占侧边栏。
	cs := a.coins
	cs.baseLoaded, cs.baseLoading = true, false
	cs.balance, cs.balanceOK, cs.rank, cs.rankOK = 1234, true, 3, true
	cs.sign = coinSignStatus{Known: true, Signed: true, Streak: 5}
	cs.todayLoaded = true
	cs.todayItems = []coinTransaction{
		{ID: "t1", Reason: "checkin", Amount: 5, CreatedAt: "2026-11-12T02:00:00Z"},
		{ID: "t2", Reason: "post", Amount: -2, CreatedAt: "2026-11-12T03:00:00Z"},
	}
	cs.todayIncome, cs.todayExpense, cs.todayNet = 5, 2, 3
	cs.historyLoaded = true
	cs.historyTotal, cs.historyTotalPages, cs.historyPage = 1, 1, 1
	cs.historyItems = []coinTransaction{
		{ID: "h1", Reason: "post", Amount: -2, BaseAmount: -4, HasDiscount: true,
			CreatedAt: "2026-11-11T02:00:00Z", RelatePath: "/post/work/ABCD1234", RelateTitle: "一个帖子"},
	}
	cs.dailyLoaded = true
	cs.dailyItems = []coinDailyFlow{{Date: "2026-11-12", Income: 5, Expense: 2, Net: 3}}
	cs.breakdownLoaded = true
	cs.breakdownItems = []coinBreakdown{{Reason: "checkin", Amount: 5, Ratio: 0.5}}
	cs.rankingLoaded = true
	cs.rankingItems = []coinRankEntry{
		{Rank: 1, Username: "bopomofo", Balance: 1139778, IsPro: true},
		{Rank: 2, Username: "jimmy", Balance: 99},
	}

	tt := ui.NewTester(a.coinWindowView, coinWindowWidth, coinWindowHeight)
	for _, want := range []string{"金币", "1,234 金币", "今日净收入", "+3 金币", "收入 +5 · 支出 -2", "今日明细"} {
		if !tt.HasText(want) {
			t.Fatalf("金币首页缺少 %q：%q", want, tt.Texts())
		}
	}
	for _, forbidden := range []string{"今日签到", "今日已签到", "今日未签到", "签到状态未知", "签到状态加载中…", "签到状态暂不可用"} {
		if tt.HasText(forbidden) {
			t.Fatalf("金币首页不该展示签到状态 %q：%q", forbidden, tt.Texts())
		}
	}
	if tt.HasText("今日获得") {
		t.Fatalf("金币首页还在展示今日收入：%q", tt.Texts())
	}

	if err := tt.Click("历史"); err != nil {
		t.Fatalf("切换到历史失败：%v（%q）", err, tt.Texts())
	}
	tt.Frame()
	for _, want := range []string{"金币流水", "一个帖子", "原价 -4", "共 1 条记录"} {
		if !tt.HasText(want) {
			t.Fatalf("历史页缺少 %q：%q", want, tt.Texts())
		}
	}

	if err := tt.Click("统计"); err != nil {
		t.Fatalf("切换到统计失败：%v（%q）", err, tt.Texts())
	}
	tt.Frame()
	// 统计页默认停在「列表」Tab：只显示逐日明细，不显示构成图表。
	for _, want := range []string{"列表", "图表", "近 30 天收支", "2026-11-12"} {
		if !tt.HasText(want) {
			t.Fatalf("统计页列表 Tab 缺少 %q：%q", want, tt.Texts())
		}
	}
	if tt.HasText("收入构成") {
		t.Fatalf("统计页列表 Tab 不该显示构成图：%q", tt.Texts())
	}
	if err := tt.Click("图表"); err != nil {
		t.Fatalf("切换到图表 Tab 失败：%v（%q）", err, tt.Texts())
	}
	tt.Frame()
	for _, want := range []string{"收入构成", "签到", "50.0%"} {
		if !tt.HasText(want) {
			t.Fatalf("统计页图表 Tab 缺少 %q：%q", want, tt.Texts())
		}
	}
	if tt.HasText("近 30 天收支") {
		t.Fatalf("统计页图表 Tab 不该显示逐日列表：%q", tt.Texts())
	}

	if err := tt.Click("排行"); err != nil {
		t.Fatalf("切换到排行失败：%v（%q）", err, tt.Texts())
	}
	tt.Frame()
	for _, want := range []string{"金币排行榜", "前 200 名", "bopomofo", "1,139,778 金币", "（我）"} {
		if !tt.HasText(want) {
			t.Fatalf("排行页缺少 %q：%q", want, tt.Texts())
		}
	}
}

func TestCoinBreakdownToggleReadsExpenseOnly(t *testing.T) {
	var mu sync.Mutex
	flowTypes := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/me/coins/expense-breakdown" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprint(w, `{"c":403,"code":"insufficient_scope","required_scope":["read:economy"],"m":"未开通","d":null}`)
			return
		}
		mu.Lock()
		flowTypes = append(flowTypes, r.URL.Query().Get("flow_type"))
		mu.Unlock()
		_, _ = io.WriteString(w, envelopeJSON(`[{"reason":"checkin","amount":5,"ratio":0.5}]`))
	}))
	defer srv.Close()
	a := coinTestClient(t, srv)
	a.setCoinBreakdownType("expense")
	waitCoin(t, "支出分类加载", func() bool { return a.coins.breakdownLoaded })
	mu.Lock()
	defer mu.Unlock()
	if len(flowTypes) != 1 || flowTypes[0] != "expense" {
		t.Errorf("分类请求类型不对：%v", flowTypes)
	}
	if len(a.coins.breakdownItems) != 1 {
		t.Errorf("支出分类没有解析：%+v", a.coins.breakdownItems)
	}
}

func TestCoinBreakdownRangeAllUsesRegisteredDate(t *testing.T) {
	old := coinNow
	coinNow = func() time.Time {
		return time.Date(2026, 11, 12, 12, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	}
	defer func() { coinNow = old }()

	var mu sync.Mutex
	var starts []string
	var meCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/me":
			mu.Lock()
			meCalls++
			mu.Unlock()
			_, _ = io.WriteString(w, envelopeJSON(`{"username":"jimmy","created_at":"2024-02-29T18:30:00Z"}`))
		case "/api/v1/me/coins/expense-breakdown":
			mu.Lock()
			starts = append(starts, r.URL.Query().Get("start_date"))
			mu.Unlock()
			_, _ = io.WriteString(w, envelopeJSON(`[{"reason":"checkin","amount":5,"ratio":1}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	a := coinTestClient(t, srv)

	a.setCoinBreakdownRange(coinBreakdownAll)
	waitCoin(t, "注册至今分类加载", func() bool { return a.coins.breakdownLoaded && len(a.coins.breakdownItems) == 1 })

	if a.coins.registeredDate != "2024-03-01" {
		t.Errorf("注册日期 = %q，期望 2024-03-01", a.coins.registeredDate)
	}
	mu.Lock()
	defer mu.Unlock()
	if meCalls != 1 {
		t.Errorf("/v1/me 请求次数 = %d，期望 1", meCalls)
	}
	if len(starts) != 1 || starts[0] != "2024-03-01" {
		t.Errorf("分类请求 start_date = %v，期望 [2024-03-01]", starts)
	}
}

func TestCoinBreakdownReusesProfileRegisteredDate(t *testing.T) {
	var mu sync.Mutex
	meCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/me":
			mu.Lock()
			meCalls++
			mu.Unlock()
			_, _ = io.WriteString(w, envelopeJSON(`{"username":"jimmy","created_at":"2024-02-01T08:00:00Z"}`))
		case "/api/v1/me/coins/expense-breakdown":
			_, _ = io.WriteString(w, envelopeJSON(`[]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	a := coinTestClient(t, srv)
	// 「我的」窗口已经看过资料：直接复用，不必再打一次 /v1/me。
	a.profile.infoLoaded = true
	a.profile.user.CreatedAt = "2023-01-02T10:00:00Z"

	a.setCoinBreakdownRange(coinBreakdownAll)
	waitCoin(t, "注册至今分类加载", func() bool { return a.coins.breakdownLoaded })

	if a.coins.registeredDate != "2023-01-02" {
		t.Errorf("注册日期 = %q，期望 2023-01-02", a.coins.registeredDate)
	}
	mu.Lock()
	defer mu.Unlock()
	if meCalls != 0 {
		t.Errorf("已有本人资料时不该再请求 /v1/me，实际 %d 次", meCalls)
	}
}

func TestCoinBreakdownRangeChipsInUI(t *testing.T) {
	old := coinNow
	coinNow = func() time.Time {
		return time.Date(2026, 11, 18, 12, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	}
	defer func() { coinNow = old }()
	a := testApp(t)
	a.coins.baseLoaded, a.coins.todayLoaded = true, true
	a.coins.dailyLoaded, a.coins.breakdownLoaded = true, true
	a.coins.breakdownItems = []coinBreakdown{{Reason: "checkin", Amount: 5, Ratio: 1}}
	a.coins.view = coinViewStats
	a.coins.statsTab = coinStatsChart // 构成图在「图表」Tab 里
	tt := ui.NewTester(a.coinWindowView, coinWindowWidth, coinWindowHeight)
	tt.Frame()
	for _, label := range coinBreakdownRangeLabels {
		if _, ok := tt.Find(label); !ok {
			t.Errorf("统计页缺少时间范围按钮 %q：%q", label, tt.Texts())
		}
	}
	if !tt.HasText("2026-11-01") || !tt.HasText("2026-11-18") {
		t.Errorf("统计页缺少当前区间的日期说明：%q", tt.Texts())
	}
}

// 金币窗口不展示签到状态，也不放写操作入口：签到与潘多拉都收在标题栏「我的」
// 账号菜单里，命令面板仍可签到。
func TestCoinPageHasNoWriteEntries(t *testing.T) {
	a := testApp(t)
	if err := a.auth.storeToken(tokenData{AccessToken: "tok", TokenType: "Bearer"}); err != nil {
		t.Fatal(err)
	}
	a.coins.baseLoaded, a.coins.todayLoaded, a.coins.sign = true, true, coinSignStatus{Known: true, Signed: false}
	tt := ui.NewTester(a.coinWindowView, coinWindowWidth, coinWindowHeight)
	tt.Frame()
	for _, forbidden := range []string{"今日签到", "今日已签到", "今日未签到", "签到状态未知", "签到状态加载中…", "签到状态暂不可用"} {
		if tt.HasText(forbidden) {
			t.Errorf("金币窗口不该展示签到状态 %q：%q", forbidden, tt.Texts())
		}
	}
	for _, forbidden := range []string{"立即签到", "签到领金币", "开盲盒", "打赏", "打开潘多拉", "潘多拉盲盒"} {
		if _, ok := tt.Find(forbidden); ok {
			t.Errorf("金币窗口不该出现入口 %q：%q", forbidden, tt.Texts())
		}
	}
	// 金币窗口自带标题栏与窗口按钮，和通知 / 设置窗口一致。
	for _, label := range []string{"最小化", "关闭"} {
		if _, ok := tt.Find(label); !ok {
			t.Errorf("金币窗口缺少「%s」按钮：%q", label, tt.Texts())
		}
	}
}

// 签到是金币页唯一实现的写操作：POST 不带请求体、不带幂等键；成功后按响应
// 点亮签到状态，并重新拉余额与今日明细（签到同时改变金币与流水）。
func TestCoinSignInPostsAndRefreshes(t *testing.T) {
	var mu sync.Mutex
	posts, balances, todays := 0, 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("%s 缺少令牌：%q", r.URL.Path, got)
		}
		switch {
		case r.URL.Path == "/api/v1/me/sign" && r.Method == http.MethodPost:
			if key := r.Header.Get("Idempotency-Key"); key != "" {
				t.Errorf("签到没有幂等要求，不该带 Idempotency-Key：%q", key)
			}
			if body, _ := io.ReadAll(r.Body); len(body) != 0 {
				t.Errorf("签到不该带请求体：%q", body)
			}
			mu.Lock()
			posts++
			mu.Unlock()
			_, _ = io.WriteString(w, envelopeJSON(`{"signed":true,"streak":6,"reward_coins":5}`))
		case r.URL.Path == "/api/v1/me/sign":
			_, _ = io.WriteString(w, envelopeJSON(`{"signed":true,"streak":6,"reward_coins":5}`))
		case r.URL.Path == "/api/v1/me/coins/balance":
			mu.Lock()
			balances++
			mu.Unlock()
			_, _ = io.WriteString(w, envelopeJSON(`{"coins":105}`))
		case r.URL.Path == "/api/v1/me/coins/balance-with-ranking":
			_, _ = io.WriteString(w, envelopeJSON(`{"coins":105,"rank":9}`))
		case r.URL.Path == "/api/v1/me/coins/today-transaction":
			mu.Lock()
			todays++
			mu.Unlock()
			_, _ = io.WriteString(w, envelopeJSON(`[{"id":"c1","reason":"checkin","amount":5}]`))
		case r.URL.Path == "/api/v1/pandora/today":
			_, _ = io.WriteString(w, envelopeJSON(`{"has_box":false}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	a := coinTestClient(t, srv)
	a.coins.sign = coinSignStatus{Known: true, Signed: false}
	a.signInNow()
	waitCoin(t, "签到并刷新余额", func() bool {
		return !a.coins.signBusy && a.coins.sign.Signed &&
			a.coins.balance == 105 && a.coins.todayLoaded
	})
	mu.Lock()
	gotPosts, gotBalances, gotTodays := posts, balances, todays
	mu.Unlock()
	if gotPosts != 1 {
		t.Errorf("应提交 1 次签到，实际 %d", gotPosts)
	}
	if gotBalances == 0 || gotTodays == 0 {
		t.Errorf("签到后应刷新余额与今日明细：余额 %d 次，今日 %d 次", gotBalances, gotTodays)
	}
	if a.coins.sign.Streak != 6 || a.coins.sign.Coins != 5 {
		t.Errorf("签到状态没有按响应更新：%+v", a.coins.sign)
	}
	if len(a.coins.todayItems) != 1 || a.coins.todayItems[0].Reason != "checkin" {
		t.Errorf("今日明细没有刷新：%+v", a.coins.todayItems)
	}
	if len(a.toasts) != 1 || a.toasts[0].target != toastCoins {
		t.Fatalf("签到结果应投递到金币窗口：%+v", a.toasts)
	}
	for _, want := range []string{"签到成功", "5 金币", "连续 6 天"} {
		if !strings.Contains(a.toasts[0].text, want) {
			t.Errorf("签到成功提示缺少 %q：%q", want, a.toasts[0].text)
		}
	}
}

// 今天已经签过时服务端返回 409 conflict：不要当成失败展示，按已签到处理，
// 并从签到状态接口同步连续天数。
func TestCoinSignConflictMarksSignedToday(t *testing.T) {
	var mu sync.Mutex
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/me/sign":
			if r.Method == http.MethodPost {
				mu.Lock()
				posts++
				mu.Unlock()
				w.WriteHeader(http.StatusConflict)
				_, _ = io.WriteString(w, `{"c":409,"code":"conflict","m":"今日已签到","d":null}`)
				return
			}
			_, _ = io.WriteString(w, envelopeJSON(`{"signed":true,"streak":3}`))
		case "/api/v1/me/coins/balance":
			_, _ = io.WriteString(w, envelopeJSON(`{"coins":100}`))
		case "/api/v1/me/coins/balance-with-ranking":
			_, _ = io.WriteString(w, envelopeJSON(`{"coins":100,"rank":9}`))
		case "/api/v1/pandora/today":
			_, _ = io.WriteString(w, envelopeJSON(`{"has_box":false}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	a := coinTestClient(t, srv)
	a.coins.sign = coinSignStatus{Known: true, Signed: false, Streak: 2}
	a.signInNow()
	waitCoin(t, "重复签到按已签到处理", func() bool {
		// 冲突分支还会异步重拉金币基础状态并写缓存；等它落盘后再结束用例，
		// 免得后台写入撞上 t.TempDir 的清理。
		return !a.coins.signBusy && a.coins.sign.Signed && a.coins.sign.Streak == 3 && a.coins.baseLoaded
	})
	mu.Lock()
	gotPosts := posts
	mu.Unlock()
	if gotPosts != 1 {
		t.Errorf("应提交 1 次签到，实际 %d", gotPosts)
	}
	if len(a.toasts) != 1 || !strings.Contains(a.toasts[0].text, "已经签过") {
		t.Errorf("重复签到应提示今天已经签过：%+v", a.toasts)
	}
}

// 缺少 write:economy 时和收藏 / 表态一样交给全局授权弹窗，而不是弹一条
// 普通错误 toast；授权成功后由用户自己再点一次签到。
func TestCoinSignNeedsWriteEconomyScope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/me/sign" && r.Method == http.MethodPost {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"c":403,"code":"insufficient_scope","required_scope":["write:economy"],"m":"缺少权限范围","d":null}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	a := coinTestClient(t, srv)
	a.coins.sign = coinSignStatus{Known: true, Signed: false}
	a.signInNow()
	waitCoin(t, "签到缺权限进授权弹窗", func() bool {
		return !a.coins.signBusy && a.authGate.open
	})
	found := false
	for _, scope := range a.authGate.need.Scopes {
		if scope == "write:economy" {
			found = true
		}
	}
	if !found {
		t.Errorf("授权弹窗缺少 write:economy：%+v", a.authGate.need)
	}
	if len(a.toasts) != 0 {
		t.Errorf("缺权限时不该弹普通错误 toast：%+v", a.toasts)
	}
	if a.coins.sign.Signed {
		t.Error("缺权限失败时不能把状态改成已签到")
	}
}

// 账号菜单 / 命令面板发起的签到，金币窗口通常没开。服务端返回带
// required_scope 的 insufficient_scope 时，授权弹窗必须登记在主窗口上：
// 硬编码 toastCoins 会被 demandAuthorizationFor 当成「发起窗口已关掉」而
// 整个丢掉，用户只看到一条错误提示，没有「前往授权」可点。这里用服务端
// 实际返回的完整信封（含 u / t）作为回归样本。
func TestCoinSignScopePromptFallsBackToMain(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/me/sign" && r.Method == http.MethodPost {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"c":403,"code":"insufficient_scope","required_scope":["write:economy"],"m":"缺少权限范围：write:economy","d":null,"t":1795363233804,"u":"/api/v1/me/sign"}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	a := coinTestClient(t, srv)
	a.coins.sign = coinSignStatus{Known: true, Signed: false}
	if got := a.signInAuthTarget(); got != toastMain {
		t.Fatalf("金币窗口没开时签到授权弹窗应归属主窗口，实际 %v", got)
	}
	a.signInNow()
	waitCoin(t, "签到缺权限进主窗口授权弹窗", func() bool {
		return !a.coins.signBusy && a.authGate.open
	})
	if !a.authGate.wants(toastMain) {
		t.Errorf("授权弹窗应画在主窗口：%+v", a.authGate)
	}
	if got := a.authGate.need.Scopes; len(got) != 1 || got[0] != "write:economy" {
		t.Errorf("授权弹窗缺少 write:economy：%+v", a.authGate.need)
	}
	mt := ui.NewTester(a.view, 1080, 720)
	mt.Frame()
	for _, want := range []string{"需要授权", "缺少的权限范围：write:economy", "前往授权"} {
		if !mt.HasText(want) {
			t.Errorf("主窗口授权弹窗缺少 %q：%q", want, mt.Texts())
		}
	}
}

// 服务端只回 insufficient_scope、没带 required_scope 时，签到已知需要的
// write:economy 仍要进授权弹窗，否则「前往授权」会漏掉它，用户得再授权一次。
func TestCoinSignScopePromptWithoutRequiredScope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/me/sign" && r.Method == http.MethodPost {
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"c":403,"code":"insufficient_scope","m":"缺少权限范围","d":null}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	a := coinTestClient(t, srv)
	a.coins.sign = coinSignStatus{Known: true, Signed: false}
	a.signInNow()
	waitCoin(t, "签到缺权限进授权弹窗", func() bool {
		return !a.coins.signBusy && a.authGate.open
	})
	if got := a.authGate.need.Scopes; len(got) != 1 || got[0] != "write:economy" {
		t.Errorf("授权弹窗缺少 write:economy：%+v", a.authGate.need)
	}
}

// 账号菜单的签到入口：点一下真的提交签到，气泡随后收起；金币窗口里不再有
// 这颗按钮。签到成功后气泡再打开时显示已签到。
func TestAccountMenuSignSubmits(t *testing.T) {
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/me/sign":
			if r.Method == http.MethodPost {
				posts.Add(1)
				_, _ = io.WriteString(w, envelopeJSON(`{"signed":true,"streak":6,"reward_coins":5}`))
				return
			}
			_, _ = io.WriteString(w, envelopeJSON(`{"signed":true,"streak":6}`))
		case "/api/v1/me/coins/balance":
			_, _ = io.WriteString(w, envelopeJSON(`{"coins":105}`))
		case "/api/v1/me/coins/balance-with-ranking":
			_, _ = io.WriteString(w, envelopeJSON(`{"coins":105,"rank":9}`))
		case "/api/v1/me/coins/today-transaction":
			_, _ = io.WriteString(w, envelopeJSON(`[{"id":"c1","reason":"checkin","amount":5}]`))
		case "/api/v1/pandora/today":
			_, _ = io.WriteString(w, envelopeJSON(`{"has_box":false}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	a := coinTestClient(t, srv)
	a.coins.baseLoaded, a.coins.balance, a.coins.balanceOK = true, 100, true
	a.coins.todayLoaded = true
	a.coins.sign = coinSignStatus{Known: true, Signed: false}
	called := 0
	a.onSignIn = func() { called++ }
	tt := ui.NewTester(a.view, 1080, 720)
	tt.Frame()
	openAccountMenu(t, tt)
	if !tt.HasText("今日未签到") {
		t.Fatalf("账号菜单不显示签到状态：%q", tt.Texts())
	}
	if err := tt.Click("签到"); err != nil {
		t.Fatalf("点账号菜单的签到入口失败：%v", err)
	}
	if called != 1 || a.profileMenuOpen {
		t.Errorf("点签到应提交并收起气泡：called=%d, open=%v", called, a.profileMenuOpen)
	}
	waitCoin(t, "点击签到提交", func() bool {
		return posts.Load() == 1 && !a.coins.signBusy && a.coins.sign.Signed
	})
	// 再开气泡，状态应变成已签到。
	openAccountMenu(t, tt)
	if !tt.HasText("今日已签到") {
		t.Errorf("签到后账号菜单状态没更新：%q", tt.Texts())
	}
	if _, ok := tt.Find("立即签到"); ok {
		t.Error("金币窗口的签到按钮不该出现在账号菜单里")
	}
}

// 千分位分隔符是标题栏金币数与金币窗口共用的写法。
func TestCoinThousandsGroupsDigits(t *testing.T) {
	cases := map[int]string{
		0: "0", 7: "7", 999: "999", 1000: "1,000",
		1234567: "1,234,567", -1234: "-1,234",
	}
	for n, want := range cases {
		if got := coinThousands(n); got != want {
			t.Errorf("coinThousands(%d) = %q，期望 %q", n, got, want)
		}
	}
}

// 账号菜单里的金币入口只给登录用户看：未登录时没有账号菜单，登录后点开
// 气泡显示千分位余额，点一下打开金币窗口。
func TestCoinTagShownOnlyForLoggedInUser(t *testing.T) {
	a := testApp(t)
	tt := ui.NewTester(a.view, 1080, 720)
	tt.Frame()
	if tt.HasText("💰") || tt.HasText("金币余额") {
		t.Fatalf("未登录时不该出现金币数：%q", tt.Texts())
	}

	if err := a.auth.storeToken(tokenData{
		AccessToken: "tok", TokenType: "Bearer", Username: "jimmy",
	}); err != nil {
		t.Fatal(err)
	}
	a.onAuthChanged(nil)
	// 无头测试不发真实请求，直接摆出一份余额。
	a.coins.balance, a.coins.balanceOK = 1234567, true

	tt = ui.NewTester(a.view, 1080, 720)
	tt.Frame()
	// 标题栏只留账号标识，金币数收在气泡里；不开菜单看不到余额。
	if tt.HasText("1,234,567") {
		t.Fatalf("关闭气泡时不该直接显示金币数：%q", tt.Texts())
	}
	if _, ok := tt.Find("jimmy"); !ok {
		t.Fatalf("标题栏没有账号标识：%q", tt.Texts())
	}
	openAccountMenu(t, tt)
	if !tt.HasText("1,234,567") {
		t.Fatalf("气泡里没有金币数：%q", tt.Texts())
	}
	if _, ok := tt.Find("金币"); !ok {
		t.Fatalf("气泡里没有金币入口：%q", tt.Texts())
	}

	opened := 0
	a.onCoinsOpen = func() { opened++ }
	if err := tt.Click("金币"); err != nil {
		t.Fatalf("点击金币入口失败：%v", err)
	}
	if opened != 1 {
		t.Errorf("点金币入口没有打开金币窗口：opened=%d", opened)
	}
	if a.coinWin != nil {
		t.Error("headless 测试里不该创建金币窗口")
	}
}

// 每次展开账号菜单都会重新读一次余额；不展开就不发请求。打开菜单时还会
// 顺带同步签到状态（按自然日缓存），这里用一份假服务端接住两个端点。
func TestCoinBalanceFetchedOnAccountMenuOpen(t *testing.T) {
	var hits atomic.Int32
	var balance atomic.Int64
	balance.Store(42)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/me/coins/balance":
			if got := r.Header.Get("Authorization"); got != "Bearer tok" {
				t.Errorf("余额请求缺少令牌：%q", got)
			}
			hits.Add(1)
			_, _ = io.WriteString(w, envelopeJSON(fmt.Sprintf(`{"coins":%d}`, balance.Load())))
		case "/api/v1/me/sign":
			_, _ = io.WriteString(w, envelopeJSON(`{"signed":false}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := testApp(t)
	a.autoLoad = true
	a.client.Base = srv.URL + "/api"
	if err := a.auth.storeToken(tokenData{
		AccessToken: "tok", TokenType: "Bearer", Username: "jimmy",
	}); err != nil {
		t.Fatal(err)
	}
	defer a.stopCoinTagWatch()

	// 不展开菜单：启动后不发任何余额请求。
	time.Sleep(60 * time.Millisecond)
	if got := hits.Load(); got != 0 {
		t.Fatalf("没展开菜单就请求了 %d 次余额", got)
	}

	tt := ui.NewTester(a.view, 1080, 720)
	tt.Frame()
	openAccountMenu(t, tt)
	waitCoin(t, "展开账号菜单读取余额", func() bool {
		return a.coins.balanceOK && a.coins.balance == 42 && hits.Load() == 1
	})

	// 服务端余额变了：再展开一次，标题栏与金币窗口共用的数字跟着更新。
	balance.Store(1234)
	openAccountMenu(t, tt) // 收起
	tt.Frame()
	openAccountMenu(t, tt) // 再次展开
	waitCoin(t, "再次展开刷新余额", func() bool {
		return a.coins.balance == 1234 && hits.Load() == 2
	})
}

// 金币窗口缩到最小尺寸时，视图切换与刷新都还在窗口里，且不露出签到内容。
func TestCoinWindowMinimumSize(t *testing.T) {
	a := testApp(t)
	if err := a.auth.storeToken(tokenData{
		AccessToken: "tok", TokenType: "Bearer", Username: "jimmy",
	}); err != nil {
		t.Fatal(err)
	}
	a.coins.baseLoaded, a.coins.balance, a.coins.balanceOK = true, 1234, true
	a.coins.sign = coinSignStatus{Known: true, Signed: true, Streak: 5}
	a.coins.todayLoaded = true
	tt := ui.NewTester(a.coinWindowView, coinWinMinWidth, coinWinMinHeight)
	tt.Frame()
	for _, label := range []string{"今日", "历史", "统计", "排行", "刷新"} {
		r, ok := tt.Find(label)
		if !ok {
			t.Errorf("最小窗口下缺少 %q：%q", label, tt.Texts())
			continue
		}
		if r.X < 0 || r.X+r.W > coinWinMinWidth {
			t.Errorf("%q 超出 %d 宽的窗口：x=%.0f 宽 %.0f",
				label, coinWinMinWidth, r.X, r.W)
		}
	}
	for _, forbidden := range []string{"今日签到", "今日已签到", "今日未签到", "签到状态未知"} {
		if tt.HasText(forbidden) {
			t.Errorf("最小窗口下不该展示签到状态 %q：%q", forbidden, tt.Texts())
		}
	}
	if _, ok := tt.Find("立即签到"); ok {
		t.Error("金币窗口不该有签到按钮")
	}
}

// 未登录时点金币入口先弹全局授权窗，金币窗口本身不打开。
func TestCoinWindowNeedsLogin(t *testing.T) {
	a := testApp(t)
	a.showCoinWindow()
	if !a.authGate.open {
		t.Error("未登录时应弹出授权弹窗")
	}
	if a.coinWin != nil {
		t.Error("未登录时不该打开金币窗口")
	}
}
