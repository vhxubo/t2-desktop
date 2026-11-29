package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

// 查看器把 JSON 排成一行一个节点，并记下每颗子树的逻辑行区间：点行复制的
// 就是这段，带正确的相对缩进、不带「"key": 」前缀。
func TestNetLogBodyViewJSON(t *testing.T) {
	body := `{"d":{"items":[{"id":1,"ok":true}]}}`
	v := buildNetLogBody(body)
	if !v.isJSON {
		t.Fatal("合法 JSON 应当按 JSON 排")
	}
	want := []string{
		"{",
		`  "d": {`,
		`    "items": [`,
		`      {`,
		`        "id": 1,`,
		`        "ok": true`,
		`      }`,
		`    ]`,
		`  }`,
		"}",
	}
	var got []string
	for _, ln := range v.logical {
		got = append(got, ln.text)
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("排版不对：\n%s", strings.Join(got, "\n"))
	}
	if p := v.logical[3].path; p != "$.d.items[0]" {
		t.Errorf("节点路径不对：%q", p)
	}
	if p := v.logical[4].path; p != "$.d.items[0].id" {
		t.Errorf("叶子路径不对：%q", p)
	}
	// 点「items」那颗数组：复制的是它自己的值，一层一层缩进正确。
	if got := v.block(v.logical[2].from, v.logical[2].to); got != "[\n  {\n    \"id\": 1,\n    \"ok\": true\n  }\n]" {
		t.Errorf("复制数组节点不对：\n%s", got)
	}
	// 点叶子：只复制值本身。
	if got := v.block(v.logical[4].from, v.logical[4].to); got != "1" {
		t.Errorf("复制叶子不对：%q", got)
	}
	// 根节点：整段（就是排版好的那份）。
	if got := v.block(0, len(v.logical)-1); got != strings.Join(want, "\n") {
		t.Errorf("复制整段不对：\n%s", got)
	}
}

// 被截断的 JSON 也要能一行一个节点地排；没有闭括号的容器，节点区间一直到
// 末尾，点它复制的是能看到的那部分。
func TestNetLogBodyViewTruncated(t *testing.T) {
	body := `{"d":{"items":[{"id":1,"cont`
	v := buildNetLogBody(body)
	if !v.isJSON || len(v.logical) < 4 {
		t.Fatalf("截断的 JSON 也应当进查看器：%d 行", len(v.logical))
	}
	last := v.logical[len(v.logical)-1]
	if last.to != len(v.logical)-1 {
		t.Errorf("截断的容器应当延伸到末尾：%d", last.to)
	}
	if got := v.block(v.logical[1].from, v.logical[1].to); !strings.Contains(got, `"cont`) {
		t.Errorf("截断的节点复制不出内容：%q", got)
	}
}

// 非 JSON（SSE 事件流等）按换行切，点行复制那一行。
func TestNetLogBodyViewPlain(t *testing.T) {
	body := "event: ping\ndata: {\"c\":1}\n\n"
	v := buildNetLogBody(body)
	if v.isJSON {
		t.Fatal("事件流不该按 JSON 排")
	}
	if len(v.rows) != 2 {
		t.Fatalf("应当两行（末尾空行不占位）：%d", len(v.rows))
	}
	if got := v.block(v.rows[1].From, v.rows[1].To); got != `data: {"c":1}` {
		t.Errorf("点行应复制整行：%q", got)
	}
}

// 搜索命中键名、值和路径；长行切成多段时每段都指向同一个节点。
func TestNetLogBodyViewSearch(t *testing.T) {
	body := `{"a":{"title":"你好"},"b":[{"title":"世界"},{"title":"再见"}]}`
	v := buildNetLogBody(body)
	if hits := v.hits("title"); len(hits) != 3 {
		t.Errorf("按键名搜应命中 3 处：%d", len(hits))
	}
	if hits := v.hits("b[1].title"); len(hits) != 1 {
		t.Errorf("按路径搜应命中 1 处：%d", len(hits))
	}
	if hits := v.hits("不存在的"); len(hits) != 0 {
		t.Errorf("不该有命中：%d", len(hits))
	}

	long := `{"s":"` + strings.Repeat("长", 600) + `"}`
	lv := buildNetLogBody(long)
	if len(lv.rows) < 3 {
		t.Fatalf("超长值应当切成多段：%d 行", len(lv.rows))
	}
	for _, r := range lv.rows {
		if len(r.Text) > netLogBodyRowChars {
			t.Errorf("单行超过上限：%d", len(r.Text))
		}
		if !utf8.ValidString(r.Text) {
			t.Error("切段切坏了 UTF-8 字符")
		}
	}
	if got := lv.block(lv.rows[1].From, lv.rows[1].To); !strings.Contains(got, strings.Repeat("长", 10)) {
		t.Errorf("任一段都应能复制整个节点：%d 字节", len(got))
	}
}

// 详情区的响应体是虚拟列表：点任意一行把该节点的 JSON 拷走，搜索能定位命中
// 并显示计数，上下按钮在命中之间循环。
func TestNetLogBodyViewerInteractions(t *testing.T) {
	clearProxyEnv(t)
	a := testApp(t)
	enableNetLogRecording(t, a)
	body := `{"c":0,"d":{"total":2,"items":[{"id":1,"title":"甲"},{"id":2,"title":"乙"}]}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(body))
	}))
	defer srv.Close()
	resp, err := a.proxy.Client(5 * time.Second).Get(srv.URL + "/v1/topics")
	if err != nil {
		t.Fatal(err)
	}
	io.ReadAll(resp.Body)
	resp.Body.Close()
	e := a.proxy.net.Snapshot()[0]

	tt := ui.NewTester(func(c *ui.Context) {
		a.netLogBodySection(c, e)
	}, 900, 520)
	tt.Frame()
	if !tt.HasText("点任意一行复制该节点的 JSON") {
		t.Fatalf("查看器缺少用法说明：%q", tt.Texts())
	}

	// 点叶子行：复制值本身。
	// 行文本带缩进与行尾逗号，按整串点：Click 要求文本完全一致。
	if err := tt.Click("    \"total\": 2,"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := tt.Clipboard(); got != "2" {
		t.Errorf("点叶子行应复制值本身：%q", got)
	}
	// toast 由窗口自己领走（见 netLogWindowView），这里只核对提示里的节点名。
	if got := netLogNodeLabel("$.d.total"); got != "d.total" {
		t.Errorf("节点名不对：%q", got)
	}
	if got := netLogNodeLabel("$"); got != "整段正文" {
		t.Errorf("根节点名不对：%q", got)
	}

	// 点数组行：复制整颗子树，缩进规整。
	if err := tt.Click("    \"items\": ["); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	want := "[\n  {\n    \"id\": 1,\n    \"title\": \"甲\"\n  },\n  {\n    \"id\": 2,\n    \"title\": \"乙\"\n  }\n]"
	if got := tt.Clipboard(); got != want {
		t.Errorf("点数组行应复制整颗子树：\nwant %q\ngot  %q", want, got)
	}

	// 搜索：计数、下一个 / 上一个都在命中列表上走。
	a.netLogBodyQuery = "title"
	tt.Frame()
	if !tt.HasText("1/2 处") {
		t.Fatalf("搜索没有给出命中计数：%q", tt.Texts())
	}
	if err := tt.Click("下一个"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("2/2 处") {
		t.Errorf("「下一个」没有跳到第二处：%q", tt.Texts())
	}
	if err := tt.Click("上一个"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("1/2 处") {
		t.Errorf("「上一个」没有回到第一处：%q", tt.Texts())
	}
	a.netLogBodyQuery = "不存在的词"
	tt.Frame()
	if !tt.HasText("无匹配") {
		t.Errorf("没有命中时应写明：%q", tt.Texts())
	}
}

// 命中在视口之外时，输入查询要把它滚进视野：几千行的正文靠这个定位。
func TestNetLogBodySearchScrollsToHit(t *testing.T) {
	clearProxyEnv(t)
	a := testApp(t)
	enableNetLogRecording(t, a)
	var buf strings.Builder
	buf.WriteString(`{"items":[`)
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&buf, `{"id":%d,"title":"条目"},`, i)
	}
	buf.WriteString(`{"id":0}],"needle":"尾部标记"}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(buf.String()))
	}))
	defer srv.Close()
	resp, err := a.proxy.Client(5 * time.Second).Get(srv.URL + "/v1/topics")
	if err != nil {
		t.Fatal(err)
	}
	io.ReadAll(resp.Body)
	resp.Body.Close()
	e := a.proxy.net.Snapshot()[0]

	tt := ui.NewTester(func(c *ui.Context) {
		a.netLogBodySection(c, e)
	}, 900, 520)
	tt.Frame()
	if first, _ := a.netLogBodyList.Visible(); first != 0 {
		t.Fatalf("初始应当在顶部：%d", first)
	}
	a.netLogBodyQuery = "needle"
	tt.Frame()
	first, _ := a.netLogBodyList.Visible()
	if first == 0 {
		t.Error("搜索应当把最后一个命中滚进视野")
	}
	if !tt.HasText("1/1 处") {
		t.Errorf("命中计数不对：%q", tt.Texts())
	}
}

// 排版：合法 JSON 一层两格，冒号后有空格，空容器不留空行，非 JSON 原样返回。
func TestNetIndentJSON(t *testing.T) {
	got := netPrettyJSON(`{"c":0,"m":"ok","d":{"e":{},"a":[],"t":[1,2]},"x":"a b"}`)
	want := "{\n  \"c\": 0,\n  \"m\": \"ok\",\n  \"d\": {\n    \"e\": {},\n" +
		"    \"a\": [],\n    \"t\": [\n      1,\n      2\n    ]\n  },\n  \"x\": \"a b\"\n}"
	if got != want {
		t.Errorf("缩进结果不对：\nwant %q\ngot  %q", want, got)
	}
	if s := "event: ping\ndata: {}\n\n"; netPrettyJSON(s) != s {
		t.Errorf("非 JSON 应当原样返回：%q", netPrettyJSON(s))
	}
}

// 被截断的 JSON 仍要能排出可读的形状：这是正文超长时唯一能看到的样子。
func TestNetIndentJSONKeepsTruncatedTail(t *testing.T) {
	body := `{"d":{"items":[{"id":1,"content":"正文片段"},{"id":2,"cont`
	got := netPrettyJSON(body)
	for _, want := range []string{"  \"d\": {\n", "    \"items\": [\n",
		"      {\n        \"id\": 1,\n", `"cont`} {
		if !strings.Contains(got, want) {
			t.Errorf("截断的 JSON 没有排好，缺 %q：\n%q", want, got)
		}
	}
	if strings.Count(got, "\n") < 6 {
		t.Errorf("截断的 JSON 应当分成多行：%q", got)
	}
}
